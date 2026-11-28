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
	body := []byte(`{"model":"` + modelPro + `","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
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

func TestUltraOnlyRejectsPausedModels(t *testing.T) {
	f := newMessageConcurrencyFixture(t)
	f.s.cfg.OpenAIModel = modelPro
	f.s.cfg.UltraOnly = true
	f.s.cfg.UltraContextTokens = 100_000
	task := f.tasks[0]
	if err := f.s.store.SetToken(task.ID, "test-task-token"); err != nil {
		t.Fatal(err)
	}

	for _, model := range []string{modelLite, modelPro} {
		for _, tc := range []struct {
			method, path, body, turnModel string
		}{
			{"POST", "/api/tasks", `{"model":"` + model + `"}`, ""},
			{"POST", "/api/tasks/" + task.ID + "/messages", `{"content":"hello","model":"` + model + `"}`, ""},
			{"POST", "/llm/v1/chat/completions", `{"model":"` + model + `"}`, ""},
			{"POST", "/llm/v1/chat/completions", `{"model":"` + modelUltra + `"}`, model},
			{"GET", "/llm/v1/context", "", model},
		} {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.AddCookie(f.session)
			req.Header.Set("Authorization", "Bearer test-task-token")
			req.Header.Set("X-Mika-Turn-Model", tc.turnModel)
			rec := request(f.handler, req)
			if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "model_unavailable") {
				t.Fatalf("%s %s (%s): %d %s", tc.method, tc.path, model, rec.Code, rec.Body.String())
			}
		}
	}
	if messages, err := f.s.store.Messages(task.ID); err != nil || len(messages) != 0 {
		t.Fatalf("paused messages were persisted: %v %v", messages, err)
	}
	if rec := f.post(0, ""); rec.Code != http.StatusAccepted {
		t.Fatalf("default message did not use Ultra: %d %s", rec.Code, rec.Body.String())
	}
	if model, _ := f.s.taskModels.Load(task.ID); model != modelUltra {
		t.Fatalf("default message stored model %q", model)
	}
	req := httptest.NewRequest("GET", "/llm/v1/context", nil)
	req.Header.Set("Authorization", "Bearer test-task-token")
	rec := request(f.handler, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), modelUltra) {
		t.Fatalf("default context did not use Ultra: %d %s", rec.Code, rec.Body.String())
	}
}

func TestProAvailableWithLitePaused(t *testing.T) {
	f := newMessageConcurrencyFixture(t)
	f.s.cfg.OpenAIModel = modelPro
	f.s.cfg.LiteDisabled = true
	task := f.tasks[0]
	f.s.taskModels.Store(task.ID, modelLite)
	for _, tc := range []struct {
		model string
		want  int
	}{
		{modelLite, http.StatusServiceUnavailable},
		{"", http.StatusAccepted},
		{modelPro, http.StatusAccepted},
	} {
		req := httptest.NewRequest("POST", "/api/tasks/"+task.ID+"/messages", strings.NewReader(`{"content":"hello","model":"`+tc.model+`"}`))
		req.AddCookie(f.session)
		if rec := request(f.handler, req); rec.Code != tc.want {
			t.Fatalf("model %q: %d %s", tc.model, rec.Code, rec.Body.String())
		}
	}
	if model, _ := f.s.taskModels.Load(task.ID); model != modelPro {
		t.Fatalf("model = %q, want Pro", model)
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
	req := httptest.NewRequest(http.MethodPost, "/llm/v1/chat/completions", strings.NewReader(`{"model":"`+modelPro+`","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer "+task.Token)
	rec := httptest.NewRecorder()
	s.proxyChat(rec, req)
	if rec.Code != http.StatusOK || gotModel != modelLite || gotMessage != "hi" {
		t.Fatalf("status = %d model = %q message = %q body = %s", rec.Code, gotModel, gotMessage, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/llm/v1/chat/completions", strings.NewReader(`{"model":"`+modelPro+`","messages":[{"role":"user","content":"keep"}]}`))
	req.Header.Set("Authorization", "Bearer "+task.Token)
	s.taskModels.Delete(task.ID)
	rec = httptest.NewRecorder()
	s.proxyChat(rec, req)
	if rec.Code != http.StatusOK || gotModel != modelPro || gotMessage != "keep" {
		t.Fatalf("unset model was rewritten: status = %d model = %q message = %q", rec.Code, gotModel, gotMessage)
	}
	req = httptest.NewRequest(http.MethodPost, "/llm/v1/chat/completions", strings.NewReader(`{"model":"`+retiredModelAstra+`"}`))
	req.Header.Set("Authorization", "Bearer "+task.Token)
	rec = httptest.NewRecorder()
	s.proxyChat(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不支持的模型") {
		t.Fatalf("retired model returned %d %s", rec.Code, rec.Body.String())
	}
	// Enqueuing a message with another model must not change the active turn.
	s.taskModels.Store(task.ID, modelLite)
	req = httptest.NewRequest(http.MethodPost, "/llm/v1/chat/completions", strings.NewReader(`{"model":"`+modelPro+`","messages":[{"role":"user","content":"active"}]}`))
	req.Header.Set("Authorization", "Bearer "+task.Token)
	req.Header.Set("X-Mika-Turn-Model", modelPro)
	rec = httptest.NewRecorder()
	s.proxyChat(rec, req)
	if rec.Code != http.StatusOK || gotModel != modelPro {
		t.Fatalf("active model changed by queue: status=%d model=%s", rec.Code, gotModel)
	}
}
