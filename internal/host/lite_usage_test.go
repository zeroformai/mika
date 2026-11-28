package host

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiteQuotaFreeInBothModes(t *testing.T) {
	for _, mode := range []string{taskModeWork, taskModeCode} {
		t.Run(mode, func(t *testing.T) {
			store := openTestStore(t)
			seedUser(t, store, "owner")
			s := &Server{store: store, cfg: Config{WeeklyTokenLimit: 40}}
			call := func() {
				t.Helper()
				id, output, err := s.reserveTokens("owner", modelLite, 1000, 32768, mode)
				if err != nil || id != "" || output != 32768 {
					t.Fatalf("free reservation: %q %d %v", id, output, err)
				}
				if err := store.settleTokens(id, 1_000_000); err != nil {
					t.Fatal(err)
				}
			}
			call()
			u, err := s.tokenUsage("owner")
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range u.Windows {
				if w.Used != 0 || w.Reserved != 0 || w.ResetsAt != nil {
					t.Fatalf("Lite started a quota period: %+v", u)
				}
			}
			for _, table := range []string{"account_token_usage", "account_short_token_usage"} {
				if _, err := store.db.Exec(`INSERT INTO `+table+`(user_id,total_used,resets_at) VALUES ('owner',100,?)`, time.Now().Add(time.Hour).Unix()); err != nil {
					t.Fatal(err)
				}
			}
			call()
			u, _ = s.tokenUsage("owner")
			for _, w := range u.Windows {
				if w.Used != 100 || w.Reserved != 0 {
					t.Fatalf("Lite changed historical usage: %+v", u)
				}
			}
		})
	}
}

func TestLiteMessageAndCreationWithExhaustedQuota(t *testing.T) {
	f := newMessageConcurrencyFixture(t)
	owner := f.tasks[0].UserID
	if _, err := f.s.store.db.Exec(`INSERT INTO account_token_usage(user_id,total_used,resets_at) VALUES (?,30000000,?)`, owner, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	post := func(model string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/tasks/"+f.tasks[0].ID+"/messages", strings.NewReader(`{"content":"hello","model":"`+model+`"}`))
		req.AddCookie(f.session)
		return request(f.handler, req)
	}
	if rec := post(modelPro); rec.Code != 429 {
		t.Fatalf("Pro bypassed exhaustion: %d %s", rec.Code, rec.Body.String())
	}
	if rec := post(modelLite); rec.Code != 202 {
		t.Fatalf("Lite message blocked: %d %s", rec.Code, rec.Body.String())
	}
	if rec := post(""); rec.Code != 202 {
		t.Fatalf("saved Lite model blocked: %d %s", rec.Code, rec.Body.String())
	}
	if rec := post(modelUltra); rec.Code != http.StatusForbidden {
		t.Fatalf("ordinary account reached Ultra: %d %s", rec.Code, rec.Body.String())
	}
	if rec := post(retiredModelAstra); rec.Code != http.StatusBadRequest {
		t.Fatalf("retired Astra message returned %d %s", rec.Code, rec.Body.String())
	}
	create := func(model string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/tasks", strings.NewReader(`{"model":"`+model+`"}`))
		req.AddCookie(f.session)
		return request(f.handler, req)
	}
	if rec := create(retiredModelAstra); rec.Code != http.StatusBadRequest {
		t.Fatalf("retired Astra task creation returned %d %s", rec.Code, rec.Body.String())
	}
	rec := create(modelLite)
	// Reaching the Docker fixture's 503 proves quota admission succeeded.
	var result struct{ Task Task }
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != 503 || result.Task.ID == "" {
		t.Fatalf("Lite creation blocked before runtime: %d %s", rec.Code, rec.Body.String())
	}
	if f.s.taskChatModel(result.Task.ID, false) != modelLite {
		t.Fatal("new task lost the selected model")
	}
}

func TestLiteAutomaticTitleDoesNotChargeDefaultPro(t *testing.T) {
	s, _ := securityServer(t)
	seedUser(t, s.store, "owner")
	task, err := s.store.Insert("owner", "")
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != modelLite {
			t.Errorf("title used another model: %+v %v", body, err)
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"Chat title"}}]}`)
	}))
	defer upstream.Close()
	s.models = upstream.Client()
	s.cfg.OpenAIModel, s.cfg.OpenAIBaseURL, s.cfg.OpenAIAPIKey = modelPro, upstream.URL, "fixture"
	s.taskModels.Store(task.ID, modelLite)
	events := filepath.Join(s.workspace(task.ID), ".mika", "events.jsonl")
	if err := os.MkdirAll(filepath.Dir(events), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(events, []byte("{\"seq\":1,\"type\":\"user\",\"text\":\"hello\"}\n{\"seq\":2,\"type\":\"done\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	title, err := s.summarizeConversationTitle(t.Context(), task.ID)
	if err != nil || title != "Chat title" {
		t.Fatalf("title: %q %v", title, err)
	}
	u, _ := s.tokenUsage("owner")
	for _, w := range u.Windows {
		if w.Used != 0 || w.Reserved != 0 || w.ResetsAt != nil {
			t.Fatalf("Lite title consumed quota: %+v", w)
		}
	}
}
