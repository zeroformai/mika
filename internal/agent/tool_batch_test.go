package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mika/internal/protocol"
	"mika/internal/websearch"
)

func batchSearchCalls(n int) []toolCall {
	calls := make([]toolCall, n)
	for i := range calls {
		calls[i] = toolCall{ID: fmt.Sprintf("search_%d", i), Type: "function", Function: functionCall{
			Name: "web_search", Arguments: functionArguments(fmt.Sprintf(`{"query":"query_%d"}`, i)),
		}}
	}
	return calls
}

func awaitBatchStart(t *testing.T, started <-chan string) string {
	t.Helper()
	select {
	case query := <-started:
		return query
	case <-time.After(3 * time.Second):
		t.Fatal("read batch did not start concurrently")
		return ""
	}
}

func TestToolBatchConcurrencyAndResultOrder(t *testing.T) {
	a, err := New(Config{Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan string, 6)
	finished := make(chan string, 6)
	gates := make(map[string]chan struct{})
	for i := range 6 {
		gates[fmt.Sprintf("query_%d", i)] = make(chan struct{})
	}
	var active, peak atomic.Int32
	a.tools.WebSearch = func(ctx context.Context, req websearch.Request) (websearch.Response, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		started <- req.Query
		select {
		case <-gates[req.Query]:
		case <-ctx.Done():
			return websearch.Response{}, ctx.Err()
		}
		finished <- req.Query
		return websearch.Response{Query: req.Query}, nil
	}
	calls := batchSearchCalls(6)
	a.convo = append(a.convo, oaiMessage{Role: "assistant", ToolCalls: calls})
	done := make(chan error, 1)
	go func() {
		failed, err := a.runToolCalls(ctx, calls)
		if failed && err == nil {
			err = fmt.Errorf("successful batch marked failed")
		}
		done <- err
	}()
	for i := range 4 {
		query := awaitBatchStart(t, started)
		if query == "query_4" || query == "query_5" {
			t.Fatalf("later wave started early at %d: %s", i, query)
		}
	}
	// Complete in reverse model order to exercise ordered event/transcript commits.
	for i := 3; i >= 0; i-- {
		query := fmt.Sprintf("query_%d", i)
		close(gates[query])
		if got := awaitBatchStart(t, finished); got != query {
			t.Fatalf("finished %s, want %s", got, query)
		}
	}
	for range 2 {
		awaitBatchStart(t, started)
	}
	close(gates["query_5"])
	close(gates["query_4"])
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("batch did not finish")
	}
	if peak.Load() != 4 || active.Load() != 0 {
		t.Fatalf("peak=%d active=%d", peak.Load(), active.Load())
	}
	events := a.log.After(0)
	if len(events) != 2*len(calls) {
		t.Fatalf("events=%d", len(events))
	}
	var saved []oaiMessage
	data, err := os.ReadFile(filepath.Join(a.cfg.Workspace, ".mika", "conversation.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	for i, msg := range saved[len(saved)-len(calls):] {
		query := fmt.Sprintf("query_%d", i)
		if msg.ToolCallID != calls[i].ID || msg.Content == nil || !strings.Contains(*msg.Content, query) {
			t.Fatalf("result %d out of order: %+v", i, msg)
		}
		if events[2*i].Type != protocol.TypeToolCall || !strings.Contains(events[2*i].Input, query) || events[2*i+1].Type != protocol.TypeToolResult || !strings.Contains(events[2*i+1].Output, query) {
			t.Fatalf("events %d not paired in order", i)
		}
	}
}

func TestToolBatchMutationBarriers(t *testing.T) {
	a, err := New(Config{Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	calls := []toolCall{
		{ID: "write", Function: functionCall{Name: "write_file", Arguments: `{"path":"value.txt","content":"before"}`}},
		{ID: "read-before", Function: functionCall{Name: "read_file", Arguments: `{"path":"value.txt"}`}},
		{ID: "list", Function: functionCall{Name: "list_dir", Arguments: `{}`}},
		{ID: "edit", Function: functionCall{Name: "edit_file", Arguments: `{"path":"value.txt","old_string":"before","new_string":"after"}`}},
		{ID: "read-after", Function: functionCall{Name: "read_file", Arguments: `{"path":"value.txt"}`}},
		{ID: "search-after", Function: functionCall{Name: "search", Arguments: `{"pattern":"after"}`}},
	}
	failed, err := a.runToolCalls(t.Context(), calls)
	if failed || err != nil {
		t.Fatalf("failed=%v err=%v", failed, err)
	}
	results := a.convo[len(a.convo)-len(calls):]
	if *results[1].Content != "before" || !strings.Contains(*results[2].Content, "value.txt") || *results[4].Content != "after" || !strings.Contains(*results[5].Content, "value.txt:1: after") {
		t.Fatalf("read/write ordering lost: %+v", results)
	}
}

func TestToolBatchStopsPendingCalls(t *testing.T) {
	for _, stop := range []string{"cancel", "steer"} {
		t.Run(stop, func(t *testing.T) {
			a, err := New(Config{Workspace: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			started := make(chan string, 6)
			release := make(chan struct{})
			a.tools.WebSearch = func(ctx context.Context, req websearch.Request) (websearch.Response, error) {
				started <- req.Query
				select {
				case <-release:
					return websearch.Response{Query: req.Query}, nil
				case <-ctx.Done():
					return websearch.Response{}, ctx.Err()
				}
			}
			calls := append(batchSearchCalls(6), toolCall{ID: "write", Function: functionCall{Name: "write_file", Arguments: `{"path":"skip.txt","content":"stale"}`}})
			done := make(chan error, 1)
			go func() {
				_, err := a.runToolCalls(ctx, calls)
				done <- err
			}()
			for range 4 {
				awaitBatchStart(t, started)
			}
			if stop == "cancel" {
				cancel()
			} else {
				a.turnMu.Lock()
				a.queue = append(a.queue, protocol.QueuedMessage{Content: "new plan", Steering: true})
				a.turnMu.Unlock()
				close(release)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("stopped batch did not join its workers")
			}
			select {
			case query := <-started:
				t.Fatalf("pending call started after %s: %s", stop, query)
			default:
			}
			if _, err := os.Stat(filepath.Join(a.cfg.Workspace, "skip.txt")); !os.IsNotExist(err) {
				t.Fatalf("write not skipped: %v", err)
			}
			for _, msg := range a.convo[len(a.convo)-3:] {
				if msg.Role != "tool" || !strings.HasPrefix(*msg.Content, "Skipped:") {
					t.Fatalf("missing skipped result: %+v", msg)
				}
			}
			if stop == "steer" {
				if applied, err := a.applySteering(); err != nil || !applied || *a.convo[len(a.convo)-1].Content != "new plan" {
					t.Fatalf("steering not applied after tool results: applied=%v err=%v", applied, err)
				}
			}
		})
	}
}

func TestSkippedToolBatchDoesNotTriggerRecovery(t *testing.T) {
	a, err := New(Config{Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	failed, err := a.runToolCalls(ctx, batchSearchCalls(6))
	if failed || err != nil || len(a.convo) != 7 {
		t.Fatalf("failed=%v err=%v messages=%d", failed, err, len(a.convo))
	}
}
