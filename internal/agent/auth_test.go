package agent

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAllAgentEndpointsRequireTaskSecret(t *testing.T) {
	a := &Agent{cfg: Config{LLMToken: "this-task-secret"}}
	handler := a.handler()
	for _, route := range []struct{ method, path string }{
		{"GET", "/health"}, {"GET", "/events"}, {"GET", "/files"},
		{"POST", "/message"}, {"POST", "/cancel"},
		{"POST", "/queue/example/steer"}, {"DELETE", "/queue/example"},
	} {
		for _, authorization := range []string{"", "Bearer other-task-secret", "Bearer ", "Basic this-task-secret", "this-task-secret"} {
			req := httptest.NewRequest(route.method, route.path, nil)
			req.Header.Set("Authorization", authorization)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("unauthenticated %s %s: %d", route.method, route.path, rec.Code)
			}
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("Authorization", "Bearer this-task-secret")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("authenticated health: %d %v", rec.Code, rec.Header())
	}
	a.cfg.LLMToken = ""
	req.Header.Set("Authorization", "Bearer ")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatal("missing configured secret failed open")
	}
}
