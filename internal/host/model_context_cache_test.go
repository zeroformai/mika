package host

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mika/internal/protocol"
)

func TestVerifiedModelContextSurvivesRestartWithoutNetwork(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), OpenAIBaseURL: "https://example.test/v1", OpenAIModel: "selected"}
	first := &Server{cfg: cfg, quick: &http.Client{Transport: contextTransport(func(*http.Request) (*http.Response, error) {
		return metadataResponse(200, `{"data":[{"id":"selected","context_window":1000000}]}`), nil
	})}}
	info, err := first.modelContext(t.Context())
	if err != nil || info.ContextTokens != 1000000 {
		t.Fatalf("first lookup: %+v %v", info, err)
	}
	if _, err := os.Stat(first.modelContextCachePath()); err != nil {
		t.Fatalf("successful metadata was not persisted: %v", err)
	}
	var requests atomic.Int32
	restarted := &Server{cfg: cfg, quick: &http.Client{Transport: contextTransport(func(*http.Request) (*http.Response, error) {
		requests.Add(1)
		return nil, context.DeadlineExceeded
	})}}
	again, err := restarted.modelContext(t.Context())
	if err != nil || again != info || requests.Load() != 0 {
		t.Fatalf("restart depended on online metadata: %+v %v requests=%d", again, err, requests.Load())
	}
}

func TestStaleWindowServedWhileRefreshFailsAndRemainsOnDisk(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), OpenAIBaseURL: "https://example.test/v1", OpenAIModel: "selected"}
	s := &Server{cfg: cfg}
	info := protocol.ModelContext{Model: "selected", ContextTokens: 1000000, Source: "previously-verified-provider"}
	if err := s.writeModelContextCache(info); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(s.modelContextCachePath())
	var saved savedModelContext
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	saved.FetchedAt = time.Now().Add(-7 * time.Hour)
	data, _ = json.Marshal(saved)
	if err := os.WriteFile(s.modelContextCachePath(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	s.quick = &http.Client{Transport: contextTransport(func(r *http.Request) (*http.Response, error) {
		once.Do(func() { close(started) })
		select {
		case <-release:
			return nil, context.DeadlineExceeded
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})}
	// The stale response must arrive even while the network is blocked.
	caller, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	again, err := s.modelContext(caller)
	close(release)
	if err != nil || again != info {
		t.Fatalf("stale window blocked: %+v %v", again, err)
	}
	<-started
	value, _ := s.contextFlight.Load(cfg.OpenAIBaseURL + "\x00" + cfg.OpenAIModel)
	call := value.(*modelContextCall)
	select {
	case <-call.done:
	case <-time.After(time.Second):
		t.Fatal("failed background refresh did not finish")
	}
	if call.err != nil || call.value != info {
		t.Fatalf("refresh discarded known window: %+v %v", call.value, call.err)
	}
	after, _ := os.ReadFile(s.modelContextCachePath())
	if string(after) != string(data) {
		t.Fatal("failed refresh overwrote or renewed the verified cache")
	}
}

func TestModelContextDiskCacheRejectsOtherProvidersAndModels(t *testing.T) {
	s := &Server{cfg: Config{DataDir: t.TempDir(), OpenAIBaseURL: "https://example.test/v1", OpenAIModel: "selected"}}
	info := protocol.ModelContext{Model: "selected", ContextTokens: 1000000, Source: "verified"}
	if err := s.writeModelContextCache(info); err != nil {
		t.Fatal(err)
	}
	path := s.modelContextCachePath()
	data, _ := os.ReadFile(path)
	for _, change := range []string{"provider", "model", "invalid-window", "future"} {
		var saved savedModelContext
		if err := json.Unmarshal(data, &saved); err != nil {
			t.Fatal(err)
		}
		switch change {
		case "provider":
			saved.BaseURL = "https://other.test/v1"
		case "model":
			saved.Info.Model = "different"
		case "invalid-window":
			saved.Info.ContextTokens = 0
		case "future":
			saved.FetchedAt = time.Now().Add(time.Hour)
		}
		bad, _ := json.Marshal(saved)
		if err := os.WriteFile(path, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.readModelContextCache(); got.ContextTokens != 0 {
			t.Fatalf("accepted %s cache: %+v", change, got)
		}
	}
}

func TestCatalogTimeoutIsIndependentOfQuickClientTimeout(t *testing.T) {
	s := &Server{cfg: Config{OpenAIBaseURL: "https://example.test/v1", OpenAIModel: "selected"}}
	s.quick = &http.Client{Timeout: time.Millisecond, Transport: contextTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != modelCatalogURL {
			return metadataResponse(200, `{}`), nil
		}
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) < 15*time.Second {
			t.Error("public catalog still inherits the short metadata/client deadline")
			return nil, context.DeadlineExceeded
		}
		// Exceed the quick client's limit; only the catalog's own deadline applies.
		time.Sleep(10 * time.Millisecond)
		return metadataResponse(200, `{"provider":{"api":"https://example.test/v1","models":{"selected":{"id":"selected","limit":{"context":1000000}}}}}`), nil
	})}
	info, err := s.modelContext(t.Context())
	if err != nil || info.ContextTokens != 1000000 {
		t.Fatalf("catalog timeout regression: %+v %v", info, err)
	}
}
