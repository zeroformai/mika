package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mika/internal/protocol"
)

func TestAutoContextUsesFetchedWindowForCompaction(t *testing.T) {
	for _, window := range []int{4096, 1000000} {
		t.Run(stringName(window), func(t *testing.T) {
			var metadata, summaries atomic.Int32
			llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/context" {
					metadata.Add(1)
					if r.Header.Get("Authorization") != "Bearer secret" {
						t.Error("metadata request missing task token")
					}
					_ = json.NewEncoder(w).Encode(protocol.ModelContext{Model: "stub", ContextTokens: window, Source: "test-provider"})
					return
				}
				request := readContextRequest(t, r)
				if len(request.Tools) == 0 {
					summaries.Add(1)
				}
				replyContext(w, "A brief summary or answer.")
			}))
			defer llm.Close()
			ag := testAgent(t, llm.URL, 2)
			ag.cfg.ContextTokens = 0
			ag.cfg.WorkingContextTokens = 16000
			count := 8
			if window == 1000000 {
				count = 100 // Exceeds a 16k working budget, below the actual model window.
			}
			seedContext(t, ag, count, 1500)
			ag.runTurn(t.Context(), "continue")
			ag.runTurn(t.Context(), "continue again")
			if metadata.Load() != 1 || ag.modelContext.ContextTokens != window {
				t.Fatalf("metadata=%d context=%d", metadata.Load(), ag.modelContext.ContextTokens)
			}
			if (summaries.Load() > 0) != (window == 4096) {
				t.Fatalf("summary threshold ignored actual window %d: %d summaries", window, summaries.Load())
			}
			for _, event := range ag.log.After(0) {
				if event.Type == protocol.TypeError {
					t.Fatal(event.Text)
				}
			}
		})
	}
}

func TestExpiredContextCacheSurvivesTemporaryMetadataFailure(t *testing.T) {
	var completed atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/context" {
			http.Error(w, "metadata timeout", http.StatusServiceUnavailable)
			return
		}
		readContextRequest(t, r)
		completed.Add(1)
		replyContext(w, "conversation continues")
	}))
	defer llm.Close()
	ag := testAgent(t, llm.URL, 2)
	ag.cfg.ContextTokens = 0
	ag.modelContext = protocol.ModelContext{Model: "stub", ContextTokens: 1000000, Source: "verified"}
	ag.modelContextUntil = time.Now().Add(-time.Hour)
	ag.runTurn(t.Context(), "continue")
	if completed.Load() != 1 || ag.modelContext.ContextTokens != 1000000 {
		t.Fatal("temporary failure interrupted completion or changed its threshold")
	}
	for _, event := range ag.log.After(0) {
		if event.Type == protocol.TypeError {
			t.Fatal(event.Text)
		}
	}
	// Cancellation is not treated as permission to continue with the cache.
	ag.modelContextUntil = time.Now().Add(-time.Hour)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ag.contextWindow(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel ignored: %v", err)
	}
}

func stringName(n int) string {
	if n == 4096 {
		return "small-window"
	}
	return "million-token-window"
}

func TestInvalidModelMetadataStopsBeforeCompletion(t *testing.T) {
	for _, response := range []string{
		`{"model":"different","context_tokens":1000000}`,
		`{"model":"stub","context_tokens":0}`,
		`{"model":"stub","context_tokens":-1}`,
		`{"error":"metadata unavailable"}`,
	} {
		t.Run(response, func(t *testing.T) {
			var calls atomic.Int32
			llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/v1/context" {
					t.Error("sent completion before acquiring context window")
				}
				_, _ = w.Write([]byte(response))
			}))
			defer llm.Close()
			ag := testAgent(t, llm.URL, 2)
			ag.cfg.ContextTokens = 0
			ag.runTurn(t.Context(), "ping")
			if calls.Load() != 1 || ag.modelContext.ContextTokens != 0 || !strings.Contains(eventsText(ag.log.After(0)), "元数据无效") {
				t.Fatalf("invalid metadata silently accepted: %s", eventsText(ag.log.After(0)))
			}
		})
	}
}

func TestContextWindowFollowsTurnModelAndRejectsOldCache(t *testing.T) {
	calls := 0
	fail := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if fail {
			http.Error(w, "unavailable", 503)
			return
		}
		model := r.Header.Get("X-Mika-Turn-Model")
		window := 1_000_000
		if model == "stub" {
			window = 4000
		}
		_ = json.NewEncoder(w).Encode(protocol.ModelContext{Model: model, ContextTokens: window, Source: "test"})
	}))
	defer upstream.Close()
	ag := testAgent(t, upstream.URL, 1)
	ag.cfg.ContextTokens = 0
	for _, model := range []string{"stub", "gpt-6.2-sol", "stub"} {
		ag.turnModel = model
		window, err := ag.contextWindow(t.Context())
		want := 1_000_000
		if model == "stub" {
			want = 4000
		}
		if err != nil || window != want {
			t.Fatalf("model=%s window=%d err=%v", model, window, err)
		}
	}
	if calls != 3 {
		t.Fatalf("model switch reused stale context: calls=%d", calls)
	}
	fail = true
	ag.turnModel = "gpt-6.2-sol"
	if _, err := ag.contextWindow(t.Context()); err == nil {
		t.Fatal("metadata failure reused another model's window")
	}
}
