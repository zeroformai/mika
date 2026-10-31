package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"mika/internal/protocol"
)

func TestCancelStopsTurn(t *testing.T) {
	var once sync.Once
	started := make(chan struct{})
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		select {
		case <-r.Context().Done():
		case <-t.Context().Done():
		}
	}))
	t.Cleanup(llm.Close)

	root := t.TempDir()
	ag, err := New(Config{
		Workspace:     root,
		LLMBase:       llm.URL + "/v1",
		LLMToken:      "secret",
		Model:         "stub",
		MaxSteps:      2,
		ContextTokens: 32000,
		BashTimeout:   time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := ag.handler()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/message", strings.NewReader(`{"content":"wait"}`))
	req.Header.Set("Authorization", "Bearer secret")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("message status = %d body = %s", rec.Code, rec.Body.String())
	}

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("model was not called")
	}

	cancelRec := httptest.NewRecorder()
	cancelReq := httptest.NewRequest(http.MethodPost, "/cancel", nil)
	cancelReq.Header.Set("Authorization", "Bearer secret")
	mux.ServeHTTP(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel status = %d body = %s", cancelRec.Code, cancelRec.Body.String())
	}
	var body struct {
		Stopped bool `json:"stopped"`
	}
	if err := json.Unmarshal(cancelRec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Stopped {
		t.Fatalf("stopped = false, body = %s", cancelRec.Body.String())
	}

	deadline := time.Now().Add(2 * time.Second)
	for ag.busy.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if ag.busy.Load() {
		t.Fatal("turn stayed busy after cancel")
	}
	events := ag.log.After(0)
	var sawStop, sawDone bool
	for _, event := range events {
		if event.Type == protocol.TypeError && event.Text == "已停止" {
			sawStop = true
		}
		if event.Type == protocol.TypeDone {
			sawDone = true
		}
	}
	if !sawStop || !sawDone {
		t.Fatalf("events = %#v", events)
	}
}

func TestCancelWhenIdle(t *testing.T) {
	ag, err := New(Config{Workspace: t.TempDir(), Model: "stub", LLMToken: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/cancel", nil)
	req.Header.Set("Authorization", "Bearer secret")
	ag.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Stopped bool `json:"stopped"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Stopped {
		t.Fatalf("idle cancel reported stopped, body = %s", rec.Body.String())
	}
}
