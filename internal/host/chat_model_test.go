package host

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRewriteChatModelKeepsOtherFields(t *testing.T) {
	body := []byte(`{"model":"deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	rewritten, err := rewriteChatModel(body, modelLite)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Model    string `json:"model"`
		Stream   bool   `json:"stream"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(rewritten, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Model != modelLite || !payload.Stream || len(payload.Messages) != 1 || payload.Messages[0].Content != "hi" {
		t.Fatalf("payload = %+v", payload)
	}
	if _, err := rewriteChatModel([]byte(`[]`), modelPro); err == nil {
		t.Fatal("non-object body was rewritten")
	}
}

func TestPostMessageRejectsUnknownModel(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "user_test")
	task, err := store.Insert("user_test", "")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{store: store}
	req := httptest.NewRequest(http.MethodPost, "/api/tasks/"+task.ID+"/messages", strings.NewReader(`{"content":"hello","model":"other"}`))
	req.SetPathValue("id", task.ID)
	req = req.WithContext(withUser(req.Context(), SessionUser{ID: "user_test"}))
	rec := httptest.NewRecorder()
	s.postMessage(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不支持的模型") {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if _, ok := s.taskModels.Load(task.ID); ok {
		t.Fatal("rejected model was stored")
	}
}

func TestProxyChatUsesSelectedModel(t *testing.T) {
	var gotModel string
	var gotMessage string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer private" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		var payload struct {
			Model    string `json:"model"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		gotModel = payload.Model
		if len(payload.Messages) > 0 {
			gotMessage = payload.Messages[0].Content
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: ok\n\n")
	}))
	defer upstream.Close()

	store := openTestStore(t)
	seedUser(t, store, "user_test")
	task, err := store.Insert("user_test", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus(task.ID, "running"); err != nil {
		t.Fatal(err)
	}
	task, err = store.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{
		cfg:    Config{OpenAIBaseURL: upstream.URL, OpenAIAPIKey: "private", OpenAIModel: modelPro},
		store:  store,
		models: upstream.Client(),
	}
	s.taskModels.Store(task.ID, modelLite)
	req := httptest.NewRequest(http.MethodPost, "/llm/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer "+task.Token)
	rec := httptest.NewRecorder()
	s.proxyChat(rec, req)
	if rec.Code != http.StatusOK || gotModel != modelLite || gotMessage != "hi" {
		t.Fatalf("status = %d model = %q message = %q body = %s", rec.Code, gotModel, gotMessage, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/llm/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"keep"}]}`))
	req.Header.Set("Authorization", "Bearer "+task.Token)
	s.taskModels.Delete(task.ID)
	rec = httptest.NewRecorder()
	s.proxyChat(rec, req)
	if rec.Code != http.StatusOK || gotModel != modelPro || gotMessage != "keep" {
		t.Fatalf("unset model was rewritten: status = %d model = %q message = %q", rec.Code, gotModel, gotMessage)
	}
	// Enqueuing a message with another model must not change the active turn.
	s.taskModels.Store(task.ID, modelLite)
	req = httptest.NewRequest(http.MethodPost, "/llm/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"active"}]}`))
	req.Header.Set("Authorization", "Bearer "+task.Token)
	req.Header.Set("X-Mika-Turn-Model", modelPro)
	rec = httptest.NewRecorder()
	s.proxyChat(rec, req)
	if rec.Code != http.StatusOK || gotModel != modelPro {
		t.Fatalf("active model changed by queue: status=%d model=%s", rec.Code, gotModel)
	}
}
