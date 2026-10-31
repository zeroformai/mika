package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebSearchToolUsesAuthenticatedHostProxy(t *testing.T) {
	calls := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/llm/v1/web-search" || r.Header.Get("Authorization") != "Bearer task-token" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var input struct {
			Query      string `json:"query"`
			MaxResults int    `json:"max_results"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
		}
		if input.Query != "中文 Go" || input.MaxResults != 5 {
			t.Errorf("query: %+v", input)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"query":"中文 Go","provider":"tavily","results":[{"title":"Go","url":"https://go.dev","snippet":"文档"}]}`))
	}))
	defer proxy.Close()
	a, err := New(Config{Workspace: t.TempDir(), LLMBase: proxy.URL + "/llm/v1", LLMToken: "task-token"})
	if err != nil {
		t.Fatal(err)
	}
	output, ok := a.tools.Run(t.Context(), "web_search", `{"query":" 中文 Go "}`)
	if !ok || !strings.Contains(output, "https://go.dev") || calls != 1 {
		t.Fatalf("result: %s %v, calls %d", output, ok, calls)
	}
	for _, args := range []string{`{}`, `{"query":"go","max_results":-2}`, `{"query":17}`} {
		if output, ok := a.tools.Run(t.Context(), "web_search", args); ok {
			t.Fatalf("accepted %s: %s", args, output)
		}
	}
	if calls != 1 {
		t.Fatal("invalid input reached proxy")
	}
}

func TestWebSearchProxyErrorIsToolFailure(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"free quota reached"}`))
	}))
	defer proxy.Close()
	a, err := New(Config{Workspace: t.TempDir(), LLMBase: proxy.URL, LLMToken: "token"})
	if err != nil {
		t.Fatal(err)
	}
	output, ok := a.tools.Run(t.Context(), "web_search", `{"query":"go"}`)
	if ok || output != "free quota reached" {
		t.Fatalf("result: %s %v", output, ok)
	}
}
