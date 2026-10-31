package host

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mika/internal/websearch"
)

func TestWebSearchProxyAuthAndValidation(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "search-user")
	task, err := store.Insert("search-user", "search")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	s := &Server{store: store, search: &websearch.Client{Config: websearch.Config{Provider: "tavily", TavilyKey: "host-only-secret"}, HTTP: &http.Client{Transport: contextTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "Bearer host-only-secret" {
			t.Fatal("host key was not used")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"results":[{"title":"Go","url":"https://go.dev","content":"文档"}]}`))}, nil
	})}}}
	for _, tc := range []struct {
		token, body string
		code        int
	}{
		{"", `{"query":"go"}`, 401},
		{"invalid", `{"query":"go"}`, 401},
		{task.Token, `{"query":"go","max_results":2}`, 200},
		{task.Token, `{"query":" "}`, 400},
		{task.Token, `{"query":"go","max_results":11}`, 400},
		{task.Token, `{"query":"go","url":"http://localhost"}`, 400},
		{task.Token, `{"query":"go"} {}`, 400},
		{task.Token, `{"query":"` + strings.Repeat("x", 5000) + `"}`, 400},
	} {
		r := httptest.NewRequest("POST", "http://127.0.0.1/llm/v1/web-search", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, r)
		if w.Code != tc.code || strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), task.Token) {
			t.Fatalf("response: %d %s, want %d", w.Code, w.Body.String(), tc.code)
		}
		if tc.code == 200 && !strings.Contains(w.Body.String(), "https://go.dev") {
			t.Fatal("search result missing")
		}
	}
	if calls != 1 {
		t.Fatalf("invalid requests reached upstream: %d", calls)
	}
	for _, status := range []string{"stopped", "error"} {
		if err := store.SetStatus(task.ID, status); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/llm/v1/web-search", strings.NewReader(`{"query":"go"}`))
		r.Header.Set("Authorization", "Bearer "+task.Token)
		w := httptest.NewRecorder()
		s.proxyWebSearch(w, r)
		if w.Code != 401 {
			t.Fatalf("inactive task accepted: %d", w.Code)
		}
	}
}

func TestWebSearchConfigStaysOnHost(t *testing.T) {
	t.Setenv("MIKA_WEB_SEARCH_PROVIDER", "tavily")
	t.Setenv("TAVILY_API_KEY", "tavily-host-secret")
	t.Setenv("SERPER_API_KEY", "serper-host-secret")
	t.Setenv("MIKA_SEARXNG_URL", "http://localhost:8080")
	cfg := Load(t.TempDir())
	if cfg.WebSearch.Provider != "tavily" || cfg.WebSearch.TavilyKey != "tavily-host-secret" || cfg.WebSearch.SerperKey != "serper-host-secret" || cfg.WebSearch.SearXNGURL != "http://localhost:8080" {
		t.Fatal("search config not loaded")
	}
	env := strings.Join(containerEnv(StartSpec{Token: "task-token"}), "\n")
	if strings.Contains(env, "host-secret") || strings.Contains(env, "TAVILY_API_KEY") || strings.Contains(env, "SERPER_API_KEY") {
		t.Fatal("search credentials passed to container")
	}
}
