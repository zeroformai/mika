package host

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCodeModeRequiresOwnersGitHubBeforeExecution(t *testing.T) {
	s, handler := securityServer(t)
	owner := securityAccount(t, s, "code-gate@example.com", "valid-password")
	other := securityAccount(t, s, "code-other@example.com", "valid-password")
	cookie, otherCookie := securitySession(t, s, owner), securitySession(t, s, other)
	if err := s.saveGitHub(other.ID, sessionKey(otherCookie.Value), "", "other-token", "oauth", githubConnection{Login: "other", ID: 1}); err != nil {
		t.Fatal(err)
	}
	rec := authed(handler, "POST", "/api/tasks", strings.NewReader(`{"mode":"code"}`), cookie)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "github_connection_required") {
		t.Fatalf("unconnected owner created code task: %d %s", rec.Code, rec.Body.String())
	}
	if tasks, err := s.store.List(); err != nil || len(tasks) != 0 {
		t.Fatal("blocked create wrote a task")
	}
	// Existing programming tasks remain stored, but cannot execute after unlink.
	task, err := s.store.InsertWithMode(owner.ID, "existing code", taskModeCode)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetStatus(task.ID, "running"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/messages", "/resume", "/queue/1/steer"} {
		rec := authed(handler, "POST", "/api/tasks/"+task.ID+path, strings.NewReader(`{"content":"must not execute"}`), cookie)
		if rec.Code != 403 || !strings.Contains(rec.Body.String(), "github_connection_required") {
			t.Fatalf("unconnected code operation %s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	if messages, err := s.store.Messages(task.ID); err != nil || len(messages) != 0 {
		t.Fatal("blocked message was persisted")
	}
	checkProxy := func(want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/llm/v1/chat/completions", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+task.Token)
		rec := httptest.NewRecorder()
		_, allowed := s.modelTask(rec, req)
		if want == 200 && !allowed || want != 200 && (allowed || rec.Code != want) {
			t.Fatalf("code proxy authorization: allowed=%v status=%d", allowed, rec.Code)
		}
	}
	checkProxy(403)
	// Work mode retains its ordinary behavior and reaches the unavailable Docker
	// fixture, rather than being gated by a GitHub connection.
	rec = authed(handler, "POST", "/api/tasks", strings.NewReader(`{"mode":"work"}`), cookie)
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), `"task"`) {
		t.Fatalf("work mode unexpectedly gated: %d %s", rec.Code, rec.Body.String())
	}
	if err := s.saveGitHub(owner.ID, sessionKey(cookie.Value), "", "owner-token", "oauth", githubConnection{Login: "owner", ID: 2}); err != nil {
		t.Fatal(err)
	}
	checkProxy(200)
	rec = authed(handler, "POST", "/api/tasks", strings.NewReader(`{"mode":"code"}`), cookie)
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), `"mode":"code"`) {
		t.Fatalf("connected owner could not create code task: %d %s", rec.Code, rec.Body.String())
	}
	if rec := authed(handler, "DELETE", "/api/me/github", nil, cookie); rec.Code != 200 {
		t.Fatal("unlink failed")
	}
	checkProxy(403)
	if connected, _ := s.hasGitHub(other.ID); !connected {
		t.Fatal("owner unlink affected another account")
	}
	if rec := authed(handler, "POST", "/api/tasks/"+task.ID+"/resume", nil, cookie); rec.Code != 403 {
		t.Fatal("unlinked owner resumed code task")
	}
}
