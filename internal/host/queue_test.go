package host

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestQueueOperationsRequireOwnerAndForwardTaskToken(t *testing.T) {
	var seen int
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen++
		if r.Header.Get("Authorization") != "Bearer task-secret" {
			t.Errorf("missing task authentication")
		}
		if r.Method == "POST" && r.URL.Path != "/queue/queued-id/steer" {
			t.Errorf("steer path: %s", r.URL.Path)
		}
		if r.Method == "DELETE" && r.URL.Path != "/queue/queued-id" {
			t.Errorf("delete path: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer agent.Close()
	store := openTestStore(t)
	seedUser(t, store, "user_test")
	task, err := store.Insert("user_test", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetContainer(task.ID, "container", "running", testPort(t, agent)); err != nil {
		t.Fatal(err)
	}
	if err := store.SetToken(task.ID, "task-secret"); err != nil {
		t.Fatal(err)
	}
	s := &Server{store: store, quick: agent.Client()}
	for _, method := range []string{"POST", "DELETE"} {
		for _, owner := range []bool{false, true} {
			req := httptest.NewRequest(method, "/unused", nil)
			req.SetPathValue("id", task.ID)
			req.SetPathValue("message", "queued-id")
			user := "other-user"
			if owner {
				user = "user_test"
			}
			req = req.WithContext(withUser(req.Context(), SessionUser{ID: user}))
			w := httptest.NewRecorder()
			s.queuedMessage(w, req)
			want := http.StatusNotFound
			if owner {
				want = http.StatusOK
			}
			if w.Code != want {
				t.Fatalf("owner=%v status=%d body=%s", owner, w.Code, w.Body.String())
			}
		}
	}
	if seen != 2 {
		t.Fatalf("unauthorized operations reached agent, calls=%d", seen)
	}
}
