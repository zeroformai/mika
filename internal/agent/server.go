package agent

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mika/internal/mcpclient"
	"mika/internal/protocol"
)

// defaultTurnTimeout bounds one user turn when no explicit limit is configured.
// It only limits wall-clock time; model requests and tools keep their own
// timeouts, and it is unrelated to context compression.
const defaultTurnTimeout = 2 * time.Hour

// Config is the container-side agent configuration.
type Config struct {
	MCP                  mcpclient.Config
	Mode                 string
	CanDelegate          bool
	Workspace            string
	LLMBase              string
	LLMToken             string
	Model                string
	MaxSteps             int
	ContextTokens        int
	WorkingContextTokens int
	BashTimeout          time.Duration
	TurnTimeout          time.Duration
	Addr                 string
}

// Agent serves the in-container tool loop.
type Agent struct {
	cfg               Config
	log               *eventLog
	tools             Tools
	mcp               *mcpclient.Client
	busy              atomic.Bool
	http              *http.Client
	mu                sync.Mutex
	turnMu            sync.Mutex
	turnCancel        context.CancelFunc
	queue             []protocol.QueuedMessage
	turnModel         string            // accessed only by the turn goroutine
	toolRecovery      toolRecoveryState // accessed only by the turn goroutine
	convo             []oaiMessage
	modelContext      protocol.ModelContext
	modelContextUntil time.Time
}

// New loads workspace state and prepares the tool loop.
func New(cfg Config) (*Agent, error) {
	if cfg.Workspace == "" {
		cfg.Workspace = "/workspace"
	}
	if cfg.Model == "" {
		cfg.Model = "gpt-4.1-mini"
	}
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = 15
	}
	if cfg.BashTimeout <= 0 {
		cfg.BashTimeout = 30 * time.Second
	}
	if cfg.TurnTimeout == 0 {
		cfg.TurnTimeout = defaultTurnTimeout
	}
	if cfg.Addr == "" {
		cfg.Addr = ":8080"
	}
	if err := os.MkdirAll(cfg.Workspace, 0o755); err != nil {
		return nil, err
	}
	stateDir := filepath.Join(cfg.Workspace, ".mika")
	eventLog, err := openLog(stateDir)
	if err != nil {
		return nil, err
	}
	agent := &Agent{
		cfg:  cfg,
		log:  eventLog,
		http: newHTTPClient(),
		tools: Tools{
			Workspace: cfg.Workspace,
			Timeout:   cfg.BashTimeout,
			Limit:     protocol.OutputLimitBytes,
		},
	}
	agent.tools.WebSearch = agent.webSearch
	if err := agent.loadConversation(filepath.Join(stateDir, "conversation.json")); err != nil {
		return nil, err
	}
	// The last queue snapshot also survives container restarts.
	for _, event := range agent.log.After(0) {
		if event.Type == protocol.TypeQueue {
			if err := json.Unmarshal([]byte(event.Text), &agent.queue); err != nil {
				return nil, err
			}
		}
	}
	agent.turnMu.Lock()
	agent.startNextLocked()
	agent.turnMu.Unlock()
	return agent, nil
}

// ListenAndServe blocks on the agent HTTP server.
func ListenAndServe(cfg Config) error {
	agent, err := New(cfg)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr:              agent.cfg.Addr,
		Handler:           agent.handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("agent listening on %s", cfg.Addr)
	return server.ListenAndServe()
}

func (a *Agent) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /message", a.handleMessage)
	mux.HandleFunc("POST /queue/{message}/steer", a.handleSteer)
	mux.HandleFunc("DELETE /queue/{message}", a.handleDeleteQueued)
	mux.HandleFunc("POST /cancel", a.handleCancel)
	mux.HandleFunc("GET /events", a.handleEvents)
	mux.HandleFunc("GET /files", a.handleFiles)
	mux.HandleFunc("GET /health", a.handleHealth)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		// Every endpoint, including reads and health checks, requires this
		// task's secret. An unset secret must fail closed.
		if a.cfg.LLMToken == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+a.cfg.LLMToken)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (a *Agent) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "busy": a.busy.Load()})
}

func (a *Agent) handleCancel(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"stopped": a.cancelTurn()})
}

func (a *Agent) setTurnCancel(cancel context.CancelFunc) {
	a.turnMu.Lock()
	a.turnCancel = cancel
	a.turnMu.Unlock()
}

func (a *Agent) clearTurnCancel() {
	a.turnMu.Lock()
	a.turnCancel = nil
	a.turnMu.Unlock()
}

func (a *Agent) cancelTurn() bool {
	a.turnMu.Lock()
	cancel := a.turnCancel
	a.turnMu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

func (a *Agent) handleMessage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Content    string `json:"content"`
		Model      string `json:"model"`
		Repository string `json:"repository"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	content := strings.TrimSpace(body.Content)
	if content == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "content is empty"})
		return
	}
	a.enqueue(content, body.Model, body.Repository)
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

// turnContext bounds one user turn. A negative TurnTimeout means no wall-clock
// limit. Canceling still works either way, and a deleted container exits.
func (a *Agent) turnContext() (context.Context, context.CancelFunc) {
	if a.cfg.TurnTimeout > 0 {
		return context.WithTimeout(context.Background(), a.cfg.TurnTimeout)
	}
	return context.WithCancel(context.Background())
}

func (a *Agent) handleEvents(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming is unavailable"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	fmt.Fprintf(w, "retry: 2000\n\n")
	flusher.Flush()

	updates, cancel := a.log.subscribe()
	defer cancel()
	ctx := r.Context()
	for {
		batch := a.log.After(after)
		if len(batch) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-updates:
			}
			continue
		}
		for _, event := range batch {
			encoded, err := json.Marshal(event)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", event.Seq, encoded); err != nil {
				return
			}
			after = event.Seq
		}
		flusher.Flush()
	}
}

func (a *Agent) handleFiles(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if path == "" {
		path = "."
	}
	output, ok := a.tools.listDir(path)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": output})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": path, "output": output})
}

func (a *Agent) emit(event protocol.Event) {
	a.log.Append(event)
}

// newSessionConversation 用当前系统提示词开始一个新会话。
func newSessionConversation(mode ...string) []oaiMessage {
	return []oaiMessage{{Role: "system", Content: strPtr(systemPromptForSession(mode...))}}
}

func (a *Agent) loadConversation(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		a.convo = newSessionConversation(a.cfg.Mode)
		return a.saveConversation(path)
	}
	if err != nil {
		return err
	}
	if len(bytesTrim(data)) == 0 {
		a.convo = newSessionConversation(a.cfg.Mode)
		return a.saveConversation(path)
	}
	if err := json.Unmarshal(data, &a.convo); err != nil {
		return err
	}
	if len(a.convo) == 0 || a.convo[0].Role != "system" {
		a.convo = append(newSessionConversation(a.cfg.Mode), a.convo...)
	} else if a.convo[0].Content == nil || *a.convo[0].Content != systemPromptForSession(a.cfg.Mode) {
		// 恢复的任务也要拿到当前系统提示词（含内置的 humanizer-zh 写作规则），
		// 旧版本保存的会话在这里升级提示词。
		a.convo[0].Content = strPtr(systemPromptForSession(a.cfg.Mode))
	}
	return nil
}

func (a *Agent) saveLocked() error {
	return a.saveConversation(filepath.Join(a.cfg.Workspace, ".mika", "conversation.json"))
}

func (a *Agent) saveConversation(path string) error {
	return saveMessages(path, a.convo)
}

func saveMessages(path string, messages []oaiMessage) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(messages, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	file, err := os.CreateTemp(filepath.Dir(path), "conversation-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func bytesTrim(data []byte) []byte {
	return []byte(strings.TrimSpace(string(data)))
}

func writeJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}
