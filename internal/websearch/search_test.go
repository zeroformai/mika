package websearch

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestProviderContracts(t *testing.T) {
	for _, provider := range []string{"tavily", "serper", "searxng", "duckduckgo"} {
		t.Run(provider, func(t *testing.T) {
			c := Client{Config: Config{Provider: provider, TavilyKey: "tavily-secret", SerperKey: "serper-secret", SearXNGURL: "http://localhost:8080/base/"}}
			c.HTTP = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") == "Bearer task-token" {
					t.Fatal("task token sent to search service")
				}
				switch provider {
				case "tavily", "serper":
					if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
						t.Fatal("expected JSON POST")
					}
					var payload map[string]any
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Fatal(err)
					}
					if provider == "tavily" {
						if r.URL.String() != "https://api.tavily.com/search" || r.Header.Get("Authorization") != "Bearer tavily-secret" || r.Header.Get("X-API-KEY") != "" {
							t.Fatal("wrong Tavily endpoint/credentials")
						}
						if payload["query"] != "中文 & Go" || payload["max_results"] != float64(2) || payload["search_depth"] != "basic" || payload["auto_parameters"] != false || payload["include_raw_content"] != false {
							t.Fatalf("unexpected request: %v", payload)
						}
						return reply(200, `{"results":[{"title":"Go 文档","url":"https://go.dev/doc","content":"文档摘要"}]}`), nil
					}
					if r.URL.String() != "https://google.serper.dev/search" || r.Header.Get("X-API-KEY") != "serper-secret" || r.Header.Get("Authorization") != "" || payload["q"] != "中文 & Go" || payload["num"] != float64(2) {
						t.Fatal("wrong Serper request")
					}
					return reply(200, `{"organic":[{"title":"Go 文档","link":"https://go.dev/doc","snippet":"文档摘要"}]}`), nil
				case "searxng":
					if r.Method != "GET" || r.URL.Path != "/base/search" || r.URL.Query().Get("q") != "中文 & Go" || r.URL.Query().Get("format") != "json" || r.Header.Get("Authorization") != "" || r.Header.Get("X-API-KEY") != "" {
						t.Fatal("wrong SearXNG request")
					}
					return reply(200, `{"results":[{"title":"Go 文档","url":"https://go.dev/doc","content":"文档摘要"}]}`), nil
				default:
					if r.URL.Host != "html.duckduckgo.com" || r.URL.Query().Get("q") != "中文 & Go" {
						t.Fatal("wrong DuckDuckGo query")
					}
					return reply(200, `<html><div class="result results_links"><a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2Fdoc">Go <b>文档</b></a><a class="result__snippet">文档摘要</a></div></html>`), nil
				}
			})}
			result, err := c.Search(t.Context(), Request{Query: "  中文 & Go  ", MaxResults: 2})
			if err != nil || result.Provider != provider || result.Query != "中文 & Go" || len(result.Results) != 1 {
				t.Fatalf("result: %+v, %v", result, err)
			}
			if got := result.Results[0]; got.Title != "Go 文档" || got.URL != "https://go.dev/doc" || got.Snippet != "文档摘要" {
				t.Fatalf("result: %+v", got)
			}
		})
	}
}

func TestAutoFallbackAndExplicitProvider(t *testing.T) {
	for _, provider := range []string{"auto", "tavily"} {
		var calls []string
		c := Client{Config: Config{Provider: provider, TavilyKey: "secret", SerperKey: "other-secret"}, HTTP: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			calls = append(calls, r.URL.Host)
			if r.URL.Host == "api.tavily.com" {
				return reply(429, `{"error":"secret upstream body"}`), nil
			}
			return reply(200, `{"organic":[{"title":"Go","link":"https://go.dev","snippet":"docs"}]}`), nil
		})}}
		result, err := c.Search(t.Context(), Request{Query: "go"})
		if provider == "auto" {
			if err != nil || result.Provider != "serper" || len(calls) != 2 || len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "429") {
				t.Fatalf("fallback: %+v %v %v", result, err, calls)
			}
		} else if err == nil || len(calls) != 1 || strings.Contains(err.Error(), "secret") {
			t.Fatalf("explicit provider must fail without exposing upstream body: %v %v", err, calls)
		}
	}
}

func TestInvalidRequestsAndConfigDoNotUseNetwork(t *testing.T) {
	c := Client{HTTP: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network request"); return nil, nil })}}
	for _, input := range []Request{{}, {Query: " "}, {Query: strings.Repeat("中", 501)}, {Query: "x", MaxResults: -1}, {Query: "x", MaxResults: 11}} {
		if _, err := c.Search(t.Context(), input); err == nil {
			t.Fatalf("accepted %+v", input)
		}
	}
	for _, config := range []Config{{Provider: "off"}, {Provider: "unknown"}, {Provider: "tavily"}, {Provider: "serper"}, {Provider: "searxng", SearXNGURL: "file:///etc/passwd"}, {Provider: "searxng", SearXNGURL: "http://user:pass@localhost"}} {
		c.Config = config
		if _, err := c.Search(t.Context(), Request{Query: "x"}); err == nil {
			t.Fatalf("accepted %+v", config)
		}
	}
}

func TestResponseFailuresAndEmptyResults(t *testing.T) {
	for _, tc := range []struct {
		provider, body string
		code           int
		ok             bool
	}{
		{"tavily", `{"results":[]}`, 200, true},
		{"tavily", `{"unexpected":true}`, 200, false},
		{"tavily", `{"results":[],"error":"secret"}`, 200, false},
		{"tavily", `<html>error</html>`, 200, false},
		{"tavily", strings.Repeat("x", MaxResponseBytes+1), 200, false},
		{"tavily", "secret", 401, false},
		{"duckduckgo", `<form action="anomaly.js">challenge</form>`, 202, false},
		{"duckduckgo", `<form action="anomaly.js">challenge</form>`, 200, false},
		{"duckduckgo", `<html>layout changed</html>`, 200, false},
		{"duckduckgo", `<div class="no-results">No results found</div>`, 200, true},
	} {
		c := Client{Config: Config{Provider: tc.provider, TavilyKey: "secret"}, HTTP: &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) { return reply(tc.code, tc.body), nil })}}
		result, err := c.Search(t.Context(), Request{Query: "go"})
		if (err == nil) != tc.ok {
			t.Fatalf("%s/%d: %+v %v", tc.provider, tc.code, result, err)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Fatal("exposed upstream body")
		}
		if tc.ok && result.Results == nil {
			t.Fatal("empty results must serialize as an array")
		}
	}
}

func TestResultSanitizing(t *testing.T) {
	results := cleanResults([]Result{
		{Title: "unsafe", URL: "javascript:alert(1)"},
		{URL: "https://user:password@example.com"},
		{Title: "  Go\n文档 ", URL: "https://go.dev/doc#first", Snippet: strings.Repeat("中", 900)},
		{Title: "duplicate", URL: "https://go.dev/doc#second"},
		{Title: "second", URL: "https://example.com"},
		{Title: "third", URL: "https://example.net"},
	}, 2)
	if len(results) != 2 || results[0].Title != "Go 文档" || results[0].URL != "https://go.dev/doc" || len([]rune(results[0].Snippet)) != 801 || results[1].Title != "second" {
		t.Fatalf("results: %+v", results)
	}
}

func TestCancelStopsFallback(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	c := Client{Config: Config{TavilyKey: "secret", SerperKey: "secret"}, HTTP: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		cancel()
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}}
	start := time.Now()
	if _, err := c.Search(ctx, Request{Query: "go"}); err == nil || calls != 1 || time.Since(start) > time.Second {
		t.Fatalf("cancel: %v, calls: %d", err, calls)
	}
}

func TestRedirectDoesNotLeakCredentials(t *testing.T) {
	reached := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	defer target.Close()
	c := Client{Config: Config{Provider: "serper", SerperKey: "secret"}, HTTP: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		resp := reply(302, "")
		resp.Header.Set("Location", target.URL)
		return resp, nil
	})}}
	if _, err := c.Search(t.Context(), Request{Query: "go"}); err == nil || reached {
		t.Fatalf("redirect followed: %v", err)
	}
}
