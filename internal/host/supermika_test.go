package host

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func setSuperMika(t *testing.T, store *Store, userID string, member bool) {
	t.Helper()
	if _, err := store.db.Exec(`UPDATE users SET supermika = ? WHERE id = ?`, member, userID); err != nil {
		t.Fatal(err)
	}
}

func TestSuperMikaQuotaUpgradeKeepsWeeklyUsage(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "owner")
	s := &Server{store: store, cfg: Config{WeeklyTokenLimit: 100}}
	if _, err := store.db.Exec(`INSERT INTO account_short_token_usage(user_id, total_used, resets_at) VALUES ('owner', 25, ?)`,
		time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	setSuperMika(t, store, "owner", true)
	id, output, err := s.reserveTokens("owner", modelPro, 0, 1000)
	if err != nil || output != 133 {
		t.Fatalf("member output cap = %d, err = %v", output, err)
	}
	var short int
	if err := store.db.QueryRow(`SELECT count(*) FROM short_token_reservations WHERE reservation_id = ?`, id).Scan(&short); err != nil || short != 0 {
		t.Fatalf("member short reservation count = %d, err = %v", short, err)
	}
	if err := store.settleTokens(id, 100); err != nil {
		t.Fatal(err)
	}
	usage, err := s.tokenUsage("owner")
	if err != nil || len(usage.Windows) != 1 || usage.Windows[0].Kind != "weekly" ||
		usage.Windows[0].Limit != 200 || usage.Windows[0].Used != 150 {
		t.Fatalf("member usage = %+v, err = %v", usage, err)
	}
	setSuperMika(t, store, "owner", false)
	usage, err = s.tokenUsage("owner")
	if err != nil || len(usage.Windows) != 2 || usage.Windows[0].Used != 150 ||
		usage.Windows[0].Limit != 100 || usage.Windows[1].Used != 25 {
		t.Fatalf("ordinary usage after revocation = %+v, err = %v", usage, err)
	}
}

func TestSuperMikaGatesNamiAndUltra(t *testing.T) {
	s, handler := activityServer(t)
	user, cookie := activityUser(t, s)
	if rec := authed(handler, http.MethodPost, "/api/tasks", strings.NewReader(`{"mode":"nami"}`), cookie); rec.Code != http.StatusForbidden {
		t.Fatalf("ordinary Nami creation: %d %s", rec.Code, rec.Body)
	}
	if rec := authed(handler, http.MethodPost, "/api/tasks", strings.NewReader(`{"model":"`+modelUltra+`"}`), cookie); rec.Code != http.StatusForbidden {
		t.Fatalf("ordinary Ultra creation: %d %s", rec.Code, rec.Body)
	}
	setSuperMika(t, s.store, user.ID, true)
	rec := authed(handler, http.MethodPost, "/api/tasks", strings.NewReader(`{"mode":"nami","model":"`+modelUltra+`"}`), cookie)
	// The fixture has no Docker server. A persisted task confirms admission.
	view := decodeTaskResponse(t, rec, http.StatusServiceUnavailable)
	if view.Mode != taskModeNami {
		t.Fatalf("Nami mode was not saved: %+v", view)
	}
	if tasks := decodeTasks(t, authed(handler, http.MethodGet, "/api/tasks?mode=nami", nil, cookie)); len(tasks) != 1 || tasks[view.ID].Mode != taskModeNami {
		t.Fatalf("Nami task list = %+v", tasks)
	}
	task, err := s.store.Get(view.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetStatus(task.ID, "running"); err != nil {
		t.Fatal(err)
	}
	setSuperMika(t, s.store, user.ID, false)
	for _, path := range []string{"/api/tasks?mode=nami", "/api/tasks/" + task.ID, "/llm/v1/context"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookie)
		req.Header.Set("Authorization", "Bearer "+task.Token)
		if rec := request(handler, req); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "supermika_required") {
			t.Fatalf("revoked Nami access %s: %d %s", path, rec.Code, rec.Body)
		}
	}
}

func TestSuperMikaAllowsHigherEffortForLiteAndPro(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "owner")
	s := &Server{store: store, cfg: Config{OpenAIAPIKey: "model-test"}}
	effort := make(chan string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Effort string `json:"reasoning_effort"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		effort <- body.Effort
		_, _ = io.WriteString(w, `{"usage":{"total_tokens":10}}`)
	}))
	defer upstream.Close()
	s.cfg.OpenAIBaseURL = upstream.URL
	s.models = upstream.Client()
	for _, member := range []bool{false, true} {
		setSuperMika(t, store, "owner", member)
		for _, model := range []string{modelLite, modelPro} {
			rec := httptest.NewRecorder()
			task := Task{ID: "test", UserID: "owner", Mode: taskModeWork}
			payload := []byte(`{"model":"` + model + `","messages":[],"reasoning_effort":"max"}`)
			s.forwardChat(rec, httptest.NewRequest(http.MethodPost, "/", nil), task, model, payload)
			if rec.Code != http.StatusOK {
				t.Fatalf("model %s: %d %s", model, rec.Code, rec.Body)
			}
			want := ""
			if member {
				want = "high"
			}
			if got := <-effort; got != want {
				t.Fatalf("model %s, member %t: effort = %q, want %q", model, member, got, want)
			}
		}
	}
}
