package host

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mika/internal/protocol"
)

type contextTransport func(*http.Request) (*http.Response, error)

func (f contextTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func metadataResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func TestModelContextUsesUpstreamMetadataAndSharesCache(t *testing.T) {
	var calls atomic.Int32
	s := &Server{cfg: Config{OpenAIBaseURL: "https://example.test/v1", OpenAIAPIKey: "private", OpenAIModel: "selected"}}
	s.quick = &http.Client{Transport: contextTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.String() != "https://example.test/v1/models" || r.Header.Get("Authorization") != "Bearer private" {
			t.Errorf("wrong metadata request: %s", r.URL)
		}
		return metadataResponse(200, `{"data":[{"id":"other","context_window":4096},{"id":"selected","context_window":1000000,"max_input_tokens":900000}]}`), nil
	})}
	var workers sync.WaitGroup
	for i := 0; i < 10; i++ {
		workers.Go(func() {
			info, err := s.modelContext(t.Context())
			if err != nil || info.ContextTokens != 1000000 || info.InputLimit() != 900000 || info.Source != "https://example.test/v1/models" {
				t.Errorf("info=%+v err=%v", info, err)
			}
		})
	}
	workers.Wait()
	if calls.Load() != 1 {
		t.Fatalf("concurrent tasks did not share metadata: %d requests", calls.Load())
	}
	key := s.cfg.OpenAIBaseURL + "\x00" + s.cfg.OpenAIModel
	value, _ := s.contextFlight.Load(key)
	value.(*modelContextCall).expires = time.Now().Add(-time.Second)
	if _, err := s.modelContext(t.Context()); err != nil {
		t.Fatalf("expired cache was not served during refresh: %v", err)
	}
	refreshed, _ := s.contextFlight.Load(key)
	select {
	case <-refreshed.(*modelContextCall).done:
	case <-time.After(time.Second):
		t.Fatal("background refresh did not finish")
	}
	if calls.Load() != 2 {
		t.Fatalf("expired cache was not refreshed: calls=%d", calls.Load())
	}
	s.cfg.OpenAIModel = "other"
	info, err := s.modelContext(t.Context())
	if err != nil || info.ContextTokens != 4096 || calls.Load() != 3 {
		t.Fatalf("model switch reused previous model's window: %+v %v", info, err)
	}
}

func TestModelContextReadsDetailEndpoint(t *testing.T) {
	s := &Server{cfg: Config{OpenAIBaseURL: "https://example.test/v1", OpenAIModel: "vendor/selected"}}
	s.quick = &http.Client{Transport: contextTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.EscapedPath() {
		case "/v1/models":
			return metadataResponse(200, `{"data":[{"id":"vendor/selected"}]}`), nil
		case "/v1/models/vendor%2Fselected":
			return metadataResponse(200, `{"id":"vendor/selected","limit":{"context":131072,"input":120000}}`), nil
		default:
			t.Errorf("unexpected metadata request: %s", r.URL)
			return metadataResponse(404, `{}`), nil
		}
	})}
	info, err := s.modelContext(t.Context())
	if err != nil || info.ContextTokens != 131072 || info.InputLimit() != 120000 {
		t.Fatalf("info=%+v err=%v", info, err)
	}
}

func TestModelContextCatalogMatchesProviderAndModelWithoutLeakingKey(t *testing.T) {
	s := &Server{cfg: Config{OpenAIBaseURL: "https://opencode.ai/zen/go/v1", OpenAIAPIKey: "private", OpenAIModel: "deepseek-v4.1-flash"}}
	s.quick = &http.Client{Transport: contextTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != modelCatalogURL {
			return metadataResponse(200, `{"data":[{"id":"deepseek-v4.1-flash"}]}`), nil
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("upstream API key leaked to models.dev")
		}
		return metadataResponse(200, `{
		  "wrong-provider":{"api":"https://other.test/v1","models":{"deepseek-v4.1-flash":{"id":"deepseek-v4.1-flash","limit":{"context":32768}}}},
		  "opencode-go":{"api":"https://opencode.ai/inference/go/openai/v1","models":{
		    "deepseek-v4.1-flash":{"id":"deepseek-v4.1-flash","limit":{"context":1000000}},
		    "different-model":{"id":"different-model","limit":{"context":4096}}
		  }}
		}`), nil
	})}
	info, err := s.modelContext(t.Context())
	if err != nil || info.ContextTokens != 1000000 || info.Source != "models.dev/opencode-go" {
		t.Fatalf("info=%+v err=%v", info, err)
	}
}

func TestUnknownContextDoesNotFallBackToFixedWindow(t *testing.T) {
	var calls atomic.Int32
	s := &Server{cfg: Config{OpenAIBaseURL: "https://custom.test/v1", OpenAIModel: "unknown"}}
	s.quick = &http.Client{Transport: contextTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return metadataResponse(200, `{}`), nil
	})}
	for i := 0; i < 2; i++ {
		info, err := s.modelContext(t.Context())
		if err == nil || info.ContextTokens != 0 || !strings.Contains(err.Error(), "无法获取模型") {
			t.Fatalf("invented a context window: %+v %v", info, err)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("failed lookup was not cached: %d requests", calls.Load())
	}
}

func TestContextMetadataCallerCancellationDoesNotCancelOtherTasks(t *testing.T) {
	started := make(chan struct{})
	finish := make(chan struct{})
	s := &Server{cfg: Config{OpenAIBaseURL: "https://example.test/v1", OpenAIModel: "selected"}}
	s.quick = &http.Client{Transport: contextTransport(func(r *http.Request) (*http.Response, error) {
		close(started)
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-finish:
			return metadataResponse(200, `{"data":[{"id":"selected","context_length":65536}]}`), nil
		}
	})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.modelContext(ctx); done <- err }()
	<-started
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatalf("canceled caller: %v", err)
	}
	close(finish)
	info, err := s.modelContext(t.Context())
	if err != nil || info.ContextTokens != 65536 {
		t.Fatalf("shared lookup canceled: %+v %v", info, err)
	}
}

func TestContextEndpointRequiresActiveTaskToken(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "context-user")
	task, err := store.Insert("context-user", "context")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: Config{ContextTokens: 64000, OpenAIModel: "selected"}, store: store}
	for _, token := range []string{"", "invalid", task.Token} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/llm/v1/context", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, req)
		if token != task.Token {
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("invalid token accepted: %d", rec.Code)
			}
			continue
		}
		var info protocol.ModelContext
		if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil || rec.Code != 200 || info.ContextTokens != 64000 {
			t.Fatalf("valid task rejected: %d %s %v", rec.Code, rec.Body, err)
		}
	}
	if err := store.SetStatus(task.ID, "stopped"); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/llm/v1/context", nil)
	req.Header.Set("Authorization", "Bearer "+task.Token)
	rec := httptest.NewRecorder()
	s.proxyModelContext(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("inactive task accepted: %d", rec.Code)
	}
}

func TestLiveConfiguredModelContext(t *testing.T) {
	if os.Getenv("MIKA_TEST_LIVE_MODEL_METADATA") != "1" {
		t.Skip("set MIKA_TEST_LIVE_MODEL_METADATA=1 to verify configured provider metadata")
	}
	cfg := Load(filepath.Join("..", ".."))
	cfg.ContextTokens, cfg.ProContextTokens, cfg.UltraContextTokens = 0, 0, 0
	s := &Server{cfg: cfg, quick: &http.Client{Timeout: 15 * time.Second}}
	info, err := s.modelContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("model=%s context=%d input-limit=%d trigger=%d source=%s", info.Model, info.ContextTokens, info.InputLimit(), info.InputLimit()*4/5, info.Source)
}
