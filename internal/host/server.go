package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"mika/internal/mailer"
	"mika/internal/protocol"
	"mika/internal/websearch"
)

// Server is the local web console and model proxy.
type Server struct {
	cfg           Config
	store         *Store
	rt            *Runtime
	quick         *http.Client
	stream        *http.Client
	models        *http.Client
	search        *websearch.Client
	mail          emailSender
	titleFlight   sync.Map
	contextFlight sync.Map
	taskModels    sync.Map
	desktopFlight sync.Map
	authLimits    authLimiter
	messageLimits messageLimiter
	taskLifecycle messageLimiter
	captcha       *captchaService
	githubKeyMu   sync.Mutex
	githubKey     []byte
	githubHTTP    *http.Client
	casdoor       *casdoorAuth
}

// New opens the database and Docker client.
func New(cfg Config) (*Server, error) {
	if err := cfg.SMTP.Validate(); err != nil {
		return nil, err
	}
	if err := validateBrowserSecurity(cfg); err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(cfg.StaticDir, "index.html")); err != nil {
		return nil, fmt.Errorf("找不到网页资源 %s", cfg.StaticDir)
	}
	casdoor, err := newCasdoorAuth(cfg.Casdoor, cfg.PublicOrigin)
	if err != nil {
		return nil, err
	}
	store, err := Open(filepath.Join(cfg.DataDir, "mika.sqlite"))
	if err != nil {
		return nil, err
	}
	return &Server{
		cfg:     cfg,
		store:   store,
		rt:      NewRuntime(cfg),
		quick:   &http.Client{Timeout: 15 * time.Second},
		stream:  &http.Client{},
		models:  &http.Client{Timeout: 5 * time.Minute},
		search:  &websearch.Client{Config: cfg.WebSearch},
		mail:    &mailer.Client{Config: cfg.SMTP},
		casdoor: casdoor,
	}, nil
}

// Run serves the console until the process is interrupted.
func (s *Server) Run() error {
	if s.cfg.CaptchaEnabled {
		service, err := startLocalCaptcha(s.cfg)
		if err != nil {
			return fmt.Errorf("启动本地验证码: %w", err)
		}
		s.captcha = service
		defer service.close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := retireUnowned(ctx, s.store, s.stopTask); err != nil {
		log.Printf("清理无主任务: %v", err)
	}
	s.reconcile(ctx)
	cancel()

	ui := &http.Server{
		Addr:              net.JoinHostPort(s.cfg.Host, s.cfg.Port),
		Handler:           s.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	proxyMux := http.NewServeMux()
	proxyMux.HandleFunc("POST /llm/v1/chat/completions", s.proxyChat)
	proxyMux.HandleFunc("GET /llm/v1/context", s.proxyModelContext)
	proxyMux.HandleFunc("POST /llm/v1/web-search", s.proxyWebSearch)
	proxyMux.HandleFunc("POST /llm/v1/subagents", s.spawnSubagent)
	proxyMux.HandleFunc("GET /llm/v1/subagents/{child}", s.subagentResult)
	for _, method := range []string{"POST", "GET", "DELETE"} {
		proxyMux.HandleFunc(method+" /github/mcp", s.proxyGitHub)
	}
	proxy := &http.Server{
		Addr:              net.JoinHostPort("0.0.0.0", s.cfg.ProxyPort),
		Handler:           withHeaders(proxyMux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 2)
	go func() { errCh <- listen(ui) }()
	go func() { errCh <- listen(proxy) }()
	log.Printf("web console http://%s:%s", s.cfg.Host, s.cfg.Port)

	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-errCh:
		s.shutdown(ui, proxy)
		return err
	case <-signalCtx.Done():
		s.shutdown(ui, proxy)
		return nil
	}
}

func (s *Server) shutdown(servers ...*http.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, server := range servers {
		_ = server.Shutdown(ctx)
	}
	_ = s.store.Close()
	_ = s.rt.Close()
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	if s.casdoor != nil {
		mux.HandleFunc("GET /login", s.casdoorStart(false))
		mux.HandleFunc("GET /register", s.casdoorStart(true))
		mux.HandleFunc("GET "+casdoorCallbackPath, s.casdoorCallback)
		mux.HandleFunc("GET /verify-email", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		})
	} else {
		mux.HandleFunc("GET /login", s.login)
		mux.HandleFunc("POST /login", s.loginPost)
		mux.HandleFunc("GET /register", s.register)
		mux.HandleFunc("POST /register", s.registerPost)
		mux.HandleFunc("GET /verify-email", s.verifyEmailPage)
		mux.HandleFunc("POST /verify-email", s.verifyEmailPost)
		mux.HandleFunc("POST /verify-email/send", s.sendVerificationEmail)
	}
	s.captchaRoutes(mux)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /api/me", s.requireAPI(s.me))
	mux.HandleFunc("GET /api/usage", s.requireAPI(s.usage))
	mux.HandleFunc("GET /api/usage/activity", s.requireAPI(s.usageActivity))
	mux.HandleFunc("POST /api/desktop/chat", s.requireAPI(s.desktopChat))
	mux.HandleFunc("GET /api/me/github/repositories", s.requireAPI(s.gitHubRepositories))
	mux.HandleFunc("GET /api/me/github", s.requireAPI(s.gitHubStatus))
	mux.HandleFunc("DELETE /api/me/github", s.requireAPI(s.disconnectGitHub))
	mux.HandleFunc("POST /api/me/github/oauth", s.requireAPI(s.startGitHubOAuth))
	mux.HandleFunc("GET /auth/github/callback", s.requireAPI(s.gitHubOAuthCallback))
	mux.HandleFunc("GET /api/username-policy", s.requireAPI(s.usernameRules))
	mux.HandleFunc("PATCH /api/me", s.requireAPI(s.updateProfile))
	if s.casdoor == nil {
		mux.HandleFunc("PATCH /api/me/security", s.requireAPI(s.updateAccountSecurity))
		mux.HandleFunc("POST /api/me/password", s.requireAPI(s.changePassword))
	}
	mux.HandleFunc("POST /api/me/password-reminder/dismiss", s.requireAPI(s.dismissPasswordReminder))
	mux.HandleFunc("GET /api/health", s.requireAPI(s.health))
	mux.HandleFunc("GET /api/tasks", s.requireAPI(s.listTasks))
	mux.HandleFunc("POST /api/tasks", s.requireAPI(s.createTask))
	mux.HandleFunc("GET /api/tasks/{id}", s.requireAPI(s.getTask))
	mux.HandleFunc("GET /api/tasks/{id}/subagents", s.requireAPI(s.listSubagents))
	mux.HandleFunc("GET /api/tasks/{id}/history", s.requireAPI(s.history))
	mux.HandleFunc("GET /api/tasks/{id}/changes", s.requireAPI(s.taskChanges))
	mux.HandleFunc("PUT /api/tasks/{id}/seen", s.requireAPI(s.markTaskSeen))
	mux.HandleFunc("DELETE /api/tasks/{id}", s.requireAPI(s.deleteTask))
	mux.HandleFunc("POST /api/tasks/{id}/messages", s.requireAPI(s.postMessage))
	mux.HandleFunc("PUT /api/tasks/{id}/repository", s.requireAPI(s.setTaskRepository))
	mux.HandleFunc("POST /api/tasks/{id}/queue/{message}/steer", s.requireAPI(s.queuedMessage))
	mux.HandleFunc("DELETE /api/tasks/{id}/queue/{message}", s.requireAPI(s.queuedMessage))
	mux.HandleFunc("POST /api/tasks/{id}/cancel", s.requireAPI(s.cancelTask))
	mux.HandleFunc("POST /api/tasks/{id}/title", s.requireAPI(s.summarizeTitle))
	mux.HandleFunc("PATCH /api/tasks/{id}", s.requireAPI(s.renameTask))
	mux.HandleFunc("GET /api/tasks/{id}/events", s.requireAPI(s.events))
	mux.HandleFunc("GET /api/tasks/{id}/files", s.requireAPI(s.files))
	mux.HandleFunc("GET /api/tasks/{id}/file", s.requireAPI(s.file))
	mux.HandleFunc("POST /api/tasks/{id}/files", s.requireAPI(s.uploadFiles))
	mux.HandleFunc("POST /api/tasks/{id}/resume", s.requireAPI(s.resume))
	mux.HandleFunc("GET /terms", s.legalPage(legalTerms))
	mux.HandleFunc("GET /privacy", s.legalPage(legalPrivacy))
	mux.HandleFunc("POST /llm/v1/chat/completions", s.proxyChat)
	mux.HandleFunc("GET /llm/v1/context", s.proxyModelContext)
	mux.HandleFunc("POST /llm/v1/web-search", s.proxyWebSearch)
	for _, method := range []string{"POST", "GET", "DELETE"} {
		mux.HandleFunc(method+" /github/mcp", s.proxyGitHub)
	}
	mux.HandleFunc("GET /{$}", s.requirePage(s.home))
	mux.Handle("GET /", staticHandler(s.cfg.StaticDir))
	return withHeaders(s.protectBrowser(mux))
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	dockerStatus := "ok"
	dockerError := ""
	if err := s.rt.Ping(r.Context()); err != nil {
		dockerStatus = "error"
		dockerError = err.Error()
	}
	model := "configured"
	if strings.TrimSpace(s.cfg.forModel(s.cfg.defaultChatModel()).OpenAIAPIKey) == "" {
		model = "missing"
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"docker":       dockerStatus,
		"docker_error": dockerError,
		"model":        model,
	})
}

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	user, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "需要登录"})
		return
	}
	mode, err := normalizeTaskMode(r.URL.Query().Get("mode"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !allowNamiMode(w, mode, user.SuperMika) {
		return
	}
	tasks, err := s.store.ListByUserMode(user.ID, mode)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	views := make([]taskView, 0, len(tasks))
	for _, task := range tasks {
		views = append(views, s.view(task))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": views})
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title      string `json:"title"`
		Model      string `json:"model"`
		Mode       string `json:"mode"`
		Repository string `json:"repository"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
			return
		}
	}
	user, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "需要登录"})
		return
	}
	mode, err := normalizeTaskMode(body.Mode)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !allowNamiMode(w, mode, user.SuperMika) {
		return
	}
	model := strings.TrimSpace(body.Model)
	if model != "" && !allowedChatModel(model) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不支持的模型"})
		return
	}
	if model == "" {
		model = s.cfg.accountDefaultChatModel(user.SuperMika)
	}
	if !s.allowAvailableChatModel(w, model, user.SuperMika) {
		return
	}
	if !s.allowTokenQuota(w, user.ID, model) {
		return
	}
	if !s.allowCodeMode(w, user.ID, mode) {
		return
	}
	repository, status, err := s.validateRepository(r, mode, body.Repository)
	if err != nil {
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	task, err := s.store.InsertWithMode(user.ID, strings.TrimSpace(body.Title), mode, repository)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.taskModels.Store(task.ID, model)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	if err := s.startContainer(ctx, task.ID); err != nil {
		updated, getErr := s.store.Get(task.ID)
		if getErr != nil {
			updated = task
			updated.Status = "error"
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": err.Error(),
			"task":  s.view(updated),
		})
		return
	}
	writeJSON(w, http.StatusCreated, s.detail(r.Context(), mustTask(s.store, task.ID)))
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.detail(r.Context(), task))
}

func (s *Server) deleteTask(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	unlock := s.taskLifecycle.lock(task.leaderID())
	defer unlock()
	task, ok = s.task(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.removeTaskContainers(ctx, task); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if err := s.store.Delete(task.ID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.taskModels.Delete(task.ID)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) postMessage(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	if !s.allowCodeMode(w, task.UserID, task.Mode) {
		return
	}
	var body struct {
		Content string `json:"content"`
		Model   string `json:"model"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
		return
	}
	content := strings.TrimSpace(body.Content)
	if content == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "内容不能为空"})
		return
	}
	model := strings.TrimSpace(body.Model)
	if model != "" && !allowedChatModel(model) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不支持的模型"})
		return
	}
	user, _ := currentUser(r)
	if model != "" && !s.allowAvailableChatModel(w, model, user.SuperMika) {
		return
	}
	if task.Status != "running" || task.HostPort == 0 {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "容器没有在运行"})
		return
	}
	unlock := s.messageLimits.lock(task.UserID)
	defer unlock()
	quotaModel := model
	if quotaModel == "" {
		quotaModel = s.taskChatModel(task.ID, user.SuperMika)
		if allowedChatModel(quotaModel) {
			model = quotaModel
		}
	}
	if !s.allowTokenQuota(w, task.UserID, quotaModel) {
		return
	}
	if !s.allowMessage(w, r, task) {
		return
	}
	// A project switch shares this lock; use the repository saved by the last
	// completed switch rather than the task snapshot read before acquiring it.
	if updated, err := s.store.Get(task.ID); err == nil {
		task.Repository = updated.Repository
	} else {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法读取当前项目"})
		return
	}
	if err := s.store.AddMessage(task.ID, "user", content); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.store.SetTitleIfDefault(task.ID, content)
	if model != "" {
		s.taskModels.Store(task.ID, model)
	}
	// Completed or manual titles need neither a history scan nor a watcher.
	autoTitle := task.TitleAuto && strings.TrimSpace(s.cfg.forModel(s.titleModel(task.ID, user.SuperMika)).OpenAIAPIKey) != ""
	var seq int64
	if autoTitle {
		seq = lastEventSeq(filepath.Join(s.workspace(task.ID), ".mika", "events.jsonl"))
	}
	code, err := s.forwardMessage(r.Context(), task, content, model)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if code == http.StatusConflict {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "这个任务还在执行"})
		return
	}
	if code != http.StatusAccepted {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": fmt.Sprintf("agent 返回 %d", code)})
		return
	}
	if autoTitle {
		go s.summarizeAfterTurn(task.ID, seq)
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

func (s *Server) cancelTask(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	if task.Status != "running" || task.HostPort == 0 {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "容器没有在运行"})
		return
	}
	code, stopped, err := s.forwardCancel(r.Context(), task)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if code == http.StatusNotFound {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "当前容器还没有停止功能。请停止旧容器后恢复任务。"})
		return
	}
	if code != http.StatusOK {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": fmt.Sprintf("agent 返回 %d", code)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"stopped": stopped})
}

func (s *Server) renameTask(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
		return
	}
	if err := s.store.Rename(task.ID, body.Title); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	updated, err := s.store.Get(task.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": s.view(updated)})
}

func (s *Server) summarizeTitle(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	if _, err := s.ensureConversationTitle(r.Context(), task.ID); err != nil && !errors.Is(err, context.Canceled) {
		log.Printf("title %s: %v", task.ID, err)
	}
	updated, err := s.store.Get(task.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": s.view(updated)})
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	r = r.WithContext(ctx)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	go s.monitorStreamSession(r, ticker.C, cancel)
	after := r.URL.Query().Get("after")
	if task.Status == "running" && task.HostPort > 0 {
		if err := s.proxyEvents(w, r, task, after); err == nil || r.Context().Err() != nil {
			return
		}
	}
	s.replayEvents(w, r, task.ID, after)
}

func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	root := s.workspace(task.ID)
	if r.URL.Query().Get("download") == "1" {
		if err := WriteDownload(w, root, rel, maxUploadBytes); err != nil && w.Header().Get("Content-Type") == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		}
		return
	}
	preview, err := PreviewFile(root, rel)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) files(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	list, err := ListFiles(s.workspace(task.ID), r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) uploadFiles(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
		return
	}
	headers := r.MultipartForm.File["file"]
	if len(headers) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "没有选择文件"})
		return
	}
	if len(headers) > 20 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "一次最多导入 20 个文件"})
		return
	}
	rel := r.FormValue("path")
	saved := make([]FileEntry, 0, len(headers))
	root := s.workspace(task.ID)
	for _, header := range headers {
		src, err := header.Open()
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		entry, err := SaveUpload(root, rel, header.Filename, src, maxUploadBytes)
		_ = src.Close()
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		saved = append(saved, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": rel, "saved": saved})
}

func (s *Server) resume(w http.ResponseWriter, r *http.Request) {
	task, ok := s.task(w, r)
	if !ok {
		return
	}
	unlock := s.taskLifecycle.lock(task.leaderID())
	defer unlock()
	task, ok = s.task(w, r)
	if !ok {
		return
	}
	if !s.allowCodeMode(w, task.UserID, task.Mode) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	if s.rt.Running(ctx, containerRef(task)) {
		writeJSON(w, http.StatusOK, s.detail(r.Context(), mustTask(s.store, task.ID)))
		return
	}
	if err := s.startContainer(ctx, task.ID); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": err.Error(), "task": s.view(mustTask(s.store, task.ID))})
		return
	}
	writeJSON(w, http.StatusOK, s.detail(r.Context(), mustTask(s.store, task.ID)))
}

func (s *Server) proxyChat(w http.ResponseWriter, r *http.Request) {
	task, ok := s.modelTask(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
		return
	}
	model, _ := s.taskModels.Load(task.ID)
	if turnModel := r.Header.Get("X-Mika-Turn-Model"); allowedChatModel(turnModel) {
		model = turnModel
	}
	if model != nil {
		rewritten, err := rewriteChatModel(body, model.(string))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
			return
		}
		body = rewritten
	}
	var payload struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
		return
	}
	s.forwardChat(w, r, task, payload.Model, body)
}

func (s *Server) forwardChat(w http.ResponseWriter, r *http.Request, task Task, model string, body []byte) {
	member, ok := s.readSuperMikaMember(w, task.UserID)
	if !ok || !s.allowAvailableChatModel(w, model, member) {
		return
	}
	if model == modelLite || model == modelPro {
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(body, &payload); err != nil || payload == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
			return
		}
		delete(payload, "reasoning_effort")
		if member {
			payload["reasoning_effort"] = json.RawMessage(`"high"`)
		}
		body, _ = json.Marshal(payload)
	}
	provider := s.cfg.forModel(model)
	if strings.TrimSpace(provider.OpenAIAPIKey) == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "当前模型尚未配置 API 密钥"})
		return
	}
	upstream, err := http.NewRequestWithContext(r.Context(), http.MethodPost, provider.OpenAIBaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	upstream.Header.Set("Content-Type", "application/json")
	upstream.Header.Set("Authorization", "Bearer "+provider.OpenAIAPIKey)
	upstream.Header.Set("User-Agent", "mika/1.0")
	upstream.Header.Set(opencodeSessionHeader, task.ID)
	resp, err := s.meteredModels(task).Do(upstream)
	if err != nil {
		var quotaErr *tokenQuotaError
		if errors.As(err, &quotaErr) {
			writeTokenQuotaError(w, quotaErr)
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	defer resp.Body.Close()
	if contentType := resp.Header.Get("Content-Type"); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(resp.StatusCode)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 1024)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			return
		}
	}
}

func (s *Server) modelTask(w http.ResponseWriter, r *http.Request) (Task, bool) {
	w.Header().Set("Cache-Control", "no-store")
	token := bearer(r)
	if token == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return Task{}, false
	}
	task, err := s.store.TaskByToken(token)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return Task{}, false
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "token lookup failed"})
		return Task{}, false
	}
	if task.UserID == "" || (task.Status != "running" && task.Status != "creating") {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return Task{}, false
	}
	if !s.allowCodeMode(w, task.UserID, task.Mode) {
		return Task{}, false
	}
	if task.Mode == taskModeNami {
		member, ok := s.readSuperMikaMember(w, task.UserID)
		if !ok || !allowNamiMode(w, task.Mode, member) {
			return Task{}, false
		}
	}
	return task, true
}

func (s *Server) startContainer(ctx context.Context, id string) error {
	return s.startContainerWithAssignment(ctx, id, "", "")
}

func (s *Server) startContainerWithAssignment(ctx context.Context, id, prompt, model string) error {
	task, err := s.store.Get(id)
	if err != nil {
		return err
	}
	member, err := s.store.superMikaMember(task.UserID)
	if err != nil {
		return err
	}
	if task.Mode == taskModeNami && !member {
		return errors.New("Nami 只对 SuperMika 用户开放")
	}
	githubEnabled, err := s.hasGitHub(task.UserID)
	if err != nil {
		return err
	}
	if task.Mode == taskModeCode && !githubEnabled {
		return errors.New("连接至 GitHub 以使用编程")
	}
	if err := os.MkdirAll(s.workspace(id), 0o755); err != nil {
		return err
	}
	token, err := randomHex(16)
	if err != nil {
		return err
	}
	if err := s.store.SetToken(id, token); err != nil {
		return err
	}
	if err := s.store.SetStatus(id, "creating"); err != nil {
		return err
	}
	var resources *protocol.SubagentResources
	if task.ParentID != "" {
		resources = &task.Resources
	}
	started, err := s.rt.Start(ctx, StartSpec{
		TaskID:               id,
		Mode:                 task.Mode,
		Workspace:            s.workspace(id),
		Token:                token,
		Model:                s.cfg.accountDefaultChatModel(member),
		LLMBase:              fmt.Sprintf("http://host.docker.internal:%s/llm/v1", s.cfg.ProxyPort),
		MaxSteps:             s.cfg.MaxSteps,
		ContextTokens:        s.cfg.ContextTokens,
		WorkingContextTokens: s.cfg.WorkingContextTokens,
		BashTimeoutSec:       s.cfg.BashTimeoutSec,
		TurnTimeoutSec:       s.cfg.TurnTimeoutSec,
		GitHubEnabled:        githubEnabled,
		Resources:            resources,
	})
	if err != nil {
		_ = s.store.SetStatus(id, "error")
		return err
	}
	if prompt != "" {
		task.HostPort, task.Token = started.HostPort, token
		status, forwardErr := s.forwardMessage(ctx, task, prompt, model)
		if forwardErr != nil {
			err = forwardErr
		} else if status != http.StatusAccepted {
			err = fmt.Errorf("agent 返回 %d", status)
		}
	}
	if err == nil {
		err = s.store.SetContainer(id, started.ContainerID, "running", started.HostPort)
	}
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.rt.Stop(cleanup, started.ContainerID, id)
		_ = s.store.SetStatus(id, "error")
	}
	return err
}

func (s *Server) stopTask(ctx context.Context, task Task) error {
	if err := s.rt.Ping(ctx); err != nil {
		return err
	}
	s.rt.Stop(ctx, task.ContainerID, task.ID)
	return nil
}

func retireUnowned(ctx context.Context, store *Store, stop func(context.Context, Task) error) error {
	tasks, err := store.Unowned()
	if err != nil {
		return err
	}
	var errs []error
	for _, task := range tasks {
		if err := stop(ctx, task); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", task.ID, err))
			continue
		}
		if err := store.Delete(task.ID); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", task.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Server) reconcile(ctx context.Context) {
	tasks, err := s.store.List()
	if err != nil {
		log.Printf("reconcile: %v", err)
		return
	}
	for _, task := range tasks {
		ref := containerRef(task)
		if s.rt.Running(ctx, ref) {
			port := task.HostPort
			if discovered, err := s.rt.Port(ctx, ref); err == nil {
				port = discovered
			}
			containerID := task.ContainerID
			if containerID == "" {
				containerID = ref
			}
			_ = s.store.SetContainer(task.ID, containerID, "running", port)
			continue
		}
		if task.Status == "running" || task.Status == "creating" {
			_ = s.store.SetStatus(task.ID, "stopped")
		}
	}
}

func (s *Server) task(w http.ResponseWriter, r *http.Request) (Task, bool) {
	user, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "需要登录"})
		return Task{}, false
	}
	id := r.PathValue("id")
	if !validID(id) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "任务不存在"})
		return Task{}, false
	}
	task, err := s.store.Get(id)
	if errors.Is(err, ErrNotFound) || (err == nil && task.UserID != user.ID) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "任务不存在"})
		return Task{}, false
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return Task{}, false
	}
	if !allowNamiMode(w, task.Mode, user.SuperMika) {
		return Task{}, false
	}
	return task, true
}

func (s *Server) detail(ctx context.Context, task Task) map[string]any {
	page, err := protocol.ReadJSONLPage(filepath.Join(s.workspace(task.ID), ".mika", "events.jsonl"), -1, historyPageTurns)
	events := page.Events
	if err != nil {
		events = nil
	}
	if events == nil {
		events = []protocol.Event{}
	}
	busy := busyFrom(events)
	if task.Status == "running" && task.HostPort > 0 {
		if live, err := s.agentBusy(ctx, task); err == nil {
			busy = live
		}
	}
	return map[string]any{
		"task":           s.view(task),
		"events":         events,
		"history_before": page.Before,
		"busy":           busy,
	}
}

func (s *Server) forwardCancel(ctx context.Context, task Task) (int, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/cancel", task.HostPort), nil)
	if err != nil {
		return 0, false, err
	}
	req.Header.Set("Authorization", "Bearer "+task.Token)
	resp, err := s.quick.Do(req)
	if err != nil {
		return 0, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode, false, nil
	}
	var body struct {
		Stopped bool `json:"stopped"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return resp.StatusCode, false, err
	}
	return resp.StatusCode, body.Stopped, nil
}

func (s *Server) forwardMessage(ctx context.Context, task Task, content string, models ...string) (int, error) {
	message := map[string]string{"content": content}
	if task.Mode == taskModeCode && task.Repository != "" {
		message["repository"] = task.Repository
	}
	if len(models) > 0 {
		message["model"] = models[0]
	}
	body, err := json.Marshal(message)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/message", task.HostPort), bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+task.Token)
	resp, err := s.quick.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}

func (s *Server) agentBusy(ctx context.Context, task Task) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/health", task.HostPort), nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+task.Token)
	resp, err := s.quick.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("health returned %s", resp.Status)
	}
	var body struct {
		Busy bool `json:"busy"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return false, err
	}
	return body.Busy, nil
}

func (s *Server) proxyEvents(w http.ResponseWriter, r *http.Request, task Task, after string) error {
	afterSeq, _ := strconv.ParseInt(after, 10, 64)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/events?after=%d", task.HostPort, afterSeq), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+task.Token)
	resp, err := s.stream.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("events returned %s", resp.Status)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 4096)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil {
				return nil
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			return nil
		}
	}
}

func (s *Server) replayEvents(w http.ResponseWriter, r *http.Request, id, after string) {
	if r.Context().Err() != nil {
		return
	}
	afterSeq, _ := strconv.ParseInt(after, 10, 64)
	// Reconnects normally need only the newest page. Keep older history out of
	// memory unless it actually contains events this client has not seen.
	var pages [][]protocol.Event
	before := int64(-1)
	for r.Context().Err() == nil {
		page, err := protocol.ReadJSONLPage(filepath.Join(s.workspace(id), ".mika", "events.jsonl"), before, historyPageTurns)
		if err != nil {
			break
		}
		pages = append(pages, page.Events)
		caughtUp := false
		for _, event := range page.Events {
			if event.Seq <= afterSeq {
				caughtUp = true
				break
			}
		}
		if page.Before == "" || caughtUp {
			break
		}
		before, _ = strconv.ParseInt(page.Before, 10, 64)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	flusher, _ := w.(http.Flusher)
	fmt.Fprintf(w, "retry: 2000\n\n")
	for index := len(pages) - 1; index >= 0; index-- {
		for _, event := range pages[index] {
			if r.Context().Err() != nil {
				return
			}
			if event.Seq <= afterSeq {
				continue
			}
			encoded, err := json.Marshal(event)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "id: %d\ndata: %s\n\n", event.Seq, encoded)
		}
	}
	if flusher != nil {
		flusher.Flush()
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			fmt.Fprintf(w, ": ping\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}

func (s *Server) workspace(id string) string {
	return filepath.Join(s.cfg.DataDir, "tasks", id, "workspace")
}

type taskView struct {
	ID         string `json:"id"`
	Mode       string `json:"mode"`
	Repository string `json:"repository"`
	Title      string `json:"title"`
	TitleAuto  bool   `json:"title_auto"`
	Status     string `json:"status"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
	LastSeq    int64  `json:"last_seq"`
	LastType   string `json:"last_type"`
	SeenSeq    *int64 `json:"seen_seq"`
	ParentID   string `json:"parent_id,omitempty"`
}

func toView(task Task) taskView {
	return taskView{
		ID:         task.ID,
		Mode:       task.Mode,
		Repository: task.Repository,
		Title:      task.Title,
		TitleAuto:  task.TitleAuto,
		Status:     task.Status,
		CreatedAt:  task.CreatedAt,
		UpdatedAt:  task.UpdatedAt,
		SeenSeq:    task.SeenSeq,
		ParentID:   task.ParentID,
	}
}

// taskActivity returns the newest agent event recorded for a task. A missing or
// unreadable event log is not an error: the task simply has no activity yet.
// Only the tail of the log is read, so listing tasks stays cheap.
func (s *Server) taskActivity(id string) (int64, string) {
	event, ok := protocol.LastEvent(filepath.Join(s.workspace(id), ".mika", "events.jsonl"))
	if !ok {
		return 0, ""
	}
	return event.Seq, event.Type
}

// view is the client-facing task representation: the stored fields plus the
// newest agent activity the web console uses for unread and completion badges.
// Every HTTP response that carries a task must use it, otherwise renaming or
// retitling can momentarily reset the client's unread state.
func (s *Server) view(task Task) taskView {
	view := toView(task)
	view.LastSeq, view.LastType = s.taskActivity(task.ID)
	return view
}

func containerRef(task Task) string {
	if task.ContainerID != "" {
		return task.ContainerID
	}
	return containerName(task.ID)
}

func busyFrom(events []protocol.Event) bool {
	busy := false
	for _, event := range events {
		switch event.Type {
		case protocol.TypeUser:
			busy = true
		case protocol.TypeDone, protocol.TypeError:
			busy = false
		}
	}
	return busy
}

func bearer(r *http.Request) string {
	header := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if strings.HasPrefix(header, prefix) {
		return strings.TrimSpace(header[len(prefix):])
	}
	return ""
}

func mustTask(store *Store, id string) Task {
	task, err := store.Get(id)
	if err != nil {
		return Task{ID: id, Title: defaultTitle, Status: "error"}
	}
	return task
}

func listen(server *http.Server) error {
	err := server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func withHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", browserCSP("'self'"))
		next.ServeHTTP(w, r)
	})
}

func staticHandler(dir string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.html" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}
