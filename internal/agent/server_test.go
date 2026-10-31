package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mika/internal/protocol"
)

func TestTurnTimeoutDefault(t *testing.T) {
	agent, err := New(Config{Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if agent.cfg.TurnTimeout != defaultTurnTimeout {
		t.Fatalf("default turn timeout = %s", agent.cfg.TurnTimeout)
	}
}

func TestTurnTimeoutNegativeMeansNoWallClockLimit(t *testing.T) {
	agent, err := New(Config{Workspace: t.TempDir(), TurnTimeout: -1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := agent.turnContext()
	defer cancel()
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("a negative turn timeout should not impose a deadline")
	}
	if ctx.Err() != nil {
		t.Fatalf("context already done: %v", ctx.Err())
	}
}

func TestTurnTimeoutMessageNamesTheLimit(t *testing.T) {
	agent, err := New(Config{Workspace: t.TempDir(), TurnTimeout: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	text := agent.turnFailureText(ctx, context.DeadlineExceeded)
	if strings.Contains(text, "context deadline exceeded") {
		t.Fatalf("message leaks the raw Go error: %q", text)
	}
	if !strings.Contains(text, "2 小时") || !strings.Contains(text, "继续") {
		t.Fatalf("message = %q", text)
	}
}

// A turn that exceeds its wall-clock limit must stop on its own and tell the
// user what happened, instead of leaving a bare "context deadline exceeded".
func TestTurnTimeoutStopsLongTurn(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Never answer: the turn deadline must end the turn by itself. Drain the
		// request body and keep the handler bounded so Close cannot block on a
		// connection the client already abandoned.
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer llm.Close()

	agent, err := New(Config{
		Workspace:     t.TempDir(),
		LLMBase:       llm.URL + "/v1",
		LLMToken:      "secret",
		Model:         "stub",
		ContextTokens: 32000,
		BashTimeout:   time.Second,
		TurnTimeout:   80 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/message", strings.NewReader(`{"content":"run a long task"}`))
	agent.handleMessage(recorder, request)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}

	events := waitForDone(t, agent, 3*time.Second)
	var failure string
	for _, event := range events {
		if event.Type == protocol.TypeError {
			failure = event.Text
		}
	}
	if failure == "" {
		t.Fatalf("no error event: %#v", events)
	}
	if strings.Contains(failure, "context deadline exceeded") {
		t.Fatalf("message leaks the raw Go error: %q", failure)
	}
	if !strings.Contains(failure, "单轮时间上限") || !strings.Contains(failure, "继续") {
		t.Fatalf("failure = %q", failure)
	}
	if events[len(events)-1].Type != protocol.TypeDone {
		t.Fatalf("last event = %#v", events[len(events)-1])
	}
}

func waitForDone(t *testing.T, agent *Agent, timeout time.Duration) []protocol.Event {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		events := agent.log.After(0)
		if len(events) > 0 && events[len(events)-1].Type == protocol.TypeDone {
			return events
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("turn did not finish: %#v", agent.log.After(0))
	return nil
}
