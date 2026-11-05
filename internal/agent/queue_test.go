package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mika/internal/protocol"
	"mika/internal/websearch"
)

func queueRequest(t *testing.T, a *Agent, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	a.handler().ServeHTTP(w, r)
	return w
}

func waitQueueIdle(t *testing.T, a *Agent) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for a.busy.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if a.busy.Load() {
		a.cancelTurn()
		t.Fatal("queue did not finish")
	}
}

func TestQueuedMessagesAndToolBoundarySteering(t *testing.T) {
	for _, steer := range []bool{false, true} {
		t.Run(map[bool]string{false: "after_done", true: "after_tool"}[steer], func(t *testing.T) {
			var calls atomic.Int32
			var mu sync.Mutex
			var requests [][]oaiMessage
			var models []string
			llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Messages []oaiMessage `json:"messages"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				mu.Lock()
				requests = append(requests, body.Messages)
				models = append(models, r.Header.Get("X-Mika-Turn-Model"))
				mu.Unlock()
				if calls.Add(1) == 1 {
					_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"search","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"wait\"}"}},{"id":"write","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"should-skip.txt\",\"content\":\"old plan\"}"}}]}}]}`))
					return
				}
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"finished"}}]}`))
			}))
			defer llm.Close()
			a, err := New(Config{Workspace: t.TempDir(), LLMBase: llm.URL, LLMToken: "secret", ContextTokens: 32000})
			if err != nil {
				t.Fatal(err)
			}
			started, release := make(chan struct{}), make(chan struct{})
			a.tools.WebSearch = func(ctx context.Context, _ websearch.Request) (websearch.Response, error) {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
				}
				return websearch.Response{Query: "wait"}, nil
			}
			defer a.cancelTurn()
			if w := queueRequest(t, a, "POST", "/message", `{"content":"original","model":"original-model"}`); w.Code != 202 {
				t.Fatal(w.Body.String())
			}
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("tool never started")
			}
			for _, content := range []string{"queued-one", "queued-two", "delete-me"} {
				if w := queueRequest(t, a, "POST", "/message", `{"content":"`+content+`","model":"queued-model","repository":"alice/queued"}`); w.Code != 202 {
					t.Fatal(w.Body.String())
				}
			}
			a.turnMu.Lock()
			firstID, deletedID := a.queue[0].ID, a.queue[2].ID
			a.turnMu.Unlock()
			if w := queueRequest(t, a, "DELETE", "/queue/"+deletedID, ""); w.Code != 200 {
				t.Fatal(w.Body.String())
			}
			if steer {
				if w := queueRequest(t, a, "POST", "/queue/"+firstID+"/steer", ""); w.Code != 200 {
					t.Fatal(w.Body.String())
				}
			}
			for _, e := range a.log.After(0) {
				if e.Type == protocol.TypeUser && e.Text != "original" {
					t.Fatal("message processed before the tool completed")
				}
			}
			close(release)
			waitQueueIdle(t, a)
			var users []string
			var dones int
			var doneBeforeQueued bool
			for _, e := range a.log.After(0) {
				if e.Type == protocol.TypeDone {
					dones++
				}
				if e.Type == protocol.TypeUser {
					users = append(users, e.Text)
					if e.Text == "queued-one" {
						doneBeforeQueued = dones > 0
					}
				}
			}
			if strings.Join(users, ",") != "original,queued-one,queued-two" || doneBeforeQueued == steer {
				t.Fatalf("users=%v doneBeforeQueued=%v", users, doneBeforeQueued)
			}
			wantDone := 3
			if steer {
				wantDone = 2
			}
			if dones != wantDone {
				t.Fatalf("done events=%d want=%d", dones, wantDone)
			}
			_, err = os.Stat(filepath.Join(a.cfg.Workspace, "should-skip.txt"))
			if steer != os.IsNotExist(err) {
				t.Fatalf("subsequent tool skip=%v, stat=%v", steer, err)
			}
			mu.Lock()
			defer mu.Unlock()
			second := requests[1]
			if strings.Contains(*second[0].Content, "https://github.com/alice/queued") != steer {
				t.Fatalf("repository context changed outside its queued turn: %+v", second[0])
			}
			for _, event := range a.log.After(0) {
				if event.Type != protocol.TypeQueue {
					continue
				}
				var queued []protocol.QueuedMessage
				if err := json.Unmarshal([]byte(event.Text), &queued); err != nil {
					t.Fatal(err)
				}
				for _, message := range queued {
					if strings.Contains(message.Content, "GitHub") {
						t.Fatalf("system instructions leaked into queue content: %s", message.Content)
					}
				}
			}
			if steer {
				// Both tool results precede the injected user instruction, as required by Chat Completions.
				if second[len(second)-1].Role != "user" || *second[len(second)-1].Content != "queued-one" || second[len(second)-2].ToolCallID != "write" || second[len(second)-3].ToolCallID != "search" {
					t.Fatalf("invalid steering context: %+v", second)
				}
			}
			wantModel := "original-model"
			if steer {
				wantModel = "queued-model"
			}
			if models[1] != wantModel {
				t.Fatalf("queued message changed active model: %v", models)
			}
		})
	}
}

func TestQueueRestoresPendingMessages(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []oaiMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		} else if len(body.Messages) < 2 || body.Messages[0].Role != "system" || !strings.Contains(*body.Messages[0].Content, "https://github.com/alice/restored") || *body.Messages[len(body.Messages)-1].Content != "survives restart" {
			t.Errorf("restored repository context missing or mixed into user text: %+v", body.Messages)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"restored"}}]}`))
	}))
	defer llm.Close()
	root := t.TempDir()
	log, err := openLog(filepath.Join(root, ".mika"))
	if err != nil {
		t.Fatal(err)
	}
	log.Append(protocol.Event{Type: protocol.TypeQueue, Text: `[{"id":"saved","content":"survives restart","repository":"alice/restored"}]`})
	a, err := New(Config{Workspace: root, LLMBase: llm.URL, LLMToken: "secret", ContextTokens: 32000})
	if err != nil {
		t.Fatal(err)
	}
	waitQueueIdle(t, a)
	var sawUser bool
	for _, e := range a.log.After(0) {
		if e.Type == protocol.TypeUser && e.Text == "survives restart" {
			sawUser = true
		}
	}
	if !sawUser {
		t.Fatal("pending message was not restored")
	}
}

func TestSteeringDuringFinalModelResponse(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"answer"}}]}`))
	}))
	defer llm.Close()
	a, err := New(Config{Workspace: t.TempDir(), LLMBase: llm.URL, LLMToken: "secret", ContextTokens: 32000})
	if err != nil {
		t.Fatal(err)
	}
	defer a.cancelTurn()
	queueRequest(t, a, "POST", "/message", `{"content":"first"}`)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("model never started")
	}
	queueRequest(t, a, "POST", "/message", `{"content":"steer without tools"}`)
	a.turnMu.Lock()
	id := a.queue[0].ID
	a.turnMu.Unlock()
	if w := queueRequest(t, a, "POST", "/queue/"+id+"/steer", ""); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	close(release)
	waitQueueIdle(t, a)
	var dones int
	var sawSteer bool
	for _, e := range a.log.After(0) {
		if e.Type == protocol.TypeDone {
			dones++
		}
		if e.Type == protocol.TypeUser && e.Text == "steer without tools" {
			if dones != 0 {
				t.Fatal("steering incorrectly waited for a new turn")
			}
			sawSteer = true
		}
	}
	if !sawSteer || dones != 1 || calls.Load() != 2 {
		t.Fatalf("steer=%v done=%d calls=%d", sawSteer, dones, calls.Load())
	}
}

func TestConcurrentQueueAtTurnCompletion(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"done"}}]}`))
	}))
	defer llm.Close()
	a, err := New(Config{Workspace: t.TempDir(), LLMBase: llm.URL, LLMToken: "secret", ContextTokens: 32000})
	if err != nil {
		t.Fatal(err)
	}
	var senders sync.WaitGroup
	for i := 0; i < 20; i++ {
		senders.Go(func() { a.enqueue("concurrent", "") })
	}
	senders.Wait()
	waitQueueIdle(t, a)
	var users, dones int
	for _, e := range a.log.After(0) {
		if e.Type == protocol.TypeUser {
			users++
		}
		if e.Type == protocol.TypeDone {
			dones++
		}
	}
	if users != 20 || dones != 20 {
		t.Fatalf("lost queued messages: users=%d done=%d", users, dones)
	}
}
