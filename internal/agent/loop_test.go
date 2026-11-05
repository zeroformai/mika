package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mika/internal/protocol"
)

func TestRunTurnWritesFile(t *testing.T) {
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if calls.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"writing","tool_calls":[{"id":"c1","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"hello.txt\",\"content\":\"hello from mika\"}"}}]}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"wrote the file"}}]}`))
	}))
	defer llm.Close()

	root := t.TempDir()
	agent, err := New(Config{
		Workspace:     root,
		LLMBase:       llm.URL + "/v1",
		LLMToken:      "secret",
		Model:         "stub",
		MaxSteps:      4,
		ContextTokens: 32000,
		BashTimeout:   time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	agent.runTurn(t.Context(), "create hello.txt")

	body, err := os.ReadFile(filepath.Join(root, "hello.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "hello from mika" {
		t.Fatalf("file = %q", body)
	}
	events := agent.log.After(0)
	if len(events) < 2 || events[0].Seq != 1 || events[len(events)-1].Seq != int64(len(events)) {
		t.Fatalf("events = %#v", events)
	}
	var sawDone bool
	for _, event := range events {
		if event.Type == "done" {
			sawDone = true
		}
	}
	if !sawDone {
		t.Fatal("missing done event")
	}
	if !strings.Contains(eventsText(events), "wrote the file") {
		t.Fatalf("events = %#v", events)
	}
}

func TestAutoContinuePastStepBudget(t *testing.T) {
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n < 3 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"still working","tool_calls":[{"id":"c` + string(rune('0'+n)) + `","type":"function","function":{"name":"list_dir","arguments":"{}"}}]}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"finished the extra steps"}}]}`))
	}))
	defer llm.Close()

	root := t.TempDir()
	agent, err := New(Config{
		Workspace:     root,
		LLMBase:       llm.URL + "/v1",
		LLMToken:      "secret",
		Model:         "stub",
		MaxSteps:      2,
		ContextTokens: 32000,
		BashTimeout:   time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	agent.runTurn(t.Context(), "keep going")

	if calls.Load() != 3 {
		t.Fatalf("model calls = %d", calls.Load())
	}
	var sawFinal, sawError bool
	for _, event := range agent.log.After(0) {
		if event.Type == protocol.TypeUser && strings.Contains(event.Text, "Continue.") {
			t.Fatalf("continuation was shown to the user: %#v", event)
		}
		if event.Type == protocol.TypeError {
			sawError = true
		}
		if event.Type == protocol.TypeAssistant && event.Text == "finished the extra steps" {
			sawFinal = true
		}
		if strings.Contains(event.Text, "stopped after") {
			t.Fatalf("old step limit leaked: %s", event.Text)
		}
	}
	if !sawFinal || sawError {
		t.Fatalf("final=%v error=%v events=%s", sawFinal, sawError, eventsText(agent.log.After(0)))
	}
	saved, err := os.ReadFile(filepath.Join(root, ".mika", "conversation.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), continuePrompt) {
		t.Fatal("continuation instruction was not sent to the model")
	}
}

func TestContinuationLimitStopsTheTurn(t *testing.T) {
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c` + strings.Repeat("x", 0) + string(rune('a'+(n%26))) + `","type":"function","function":{"name":"list_dir","arguments":"{}"}}]}}]}`))
	}))
	defer llm.Close()

	root := t.TempDir()
	agent, err := New(Config{
		Workspace:     root,
		LLMBase:       llm.URL + "/v1",
		LLMToken:      "secret",
		Model:         "stub",
		MaxSteps:      1,
		ContextTokens: 32000,
		BashTimeout:   time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	agent.runTurn(t.Context(), "never finish")
	if calls.Load() != int32(maxSegments*(maxTurnRetries+1)) {
		t.Fatalf("model calls = %d", calls.Load())
	}
	var errorText string
	for _, event := range agent.log.After(0) {
		if event.Type == protocol.TypeError {
			errorText = event.Text
		}
		if event.Type == protocol.TypeUser && strings.Contains(event.Text, "Continue.") {
			t.Fatal("continuation was shown to the user")
		}
	}
	if errorText != continuationLimit || strings.Contains(errorText, "stopped after") {
		t.Fatalf("error = %q", errorText)
	}
}

func quietRetrySleep(t *testing.T) {
	prev := retrySleep
	retrySleep = func(ctx context.Context, _ time.Duration) error {
		return ctx.Err()
	}
	t.Cleanup(func() { retrySleep = prev })
}

func TestRetry503ThenSuccessHasNoError(t *testing.T) {
	quietRetrySleep(t)
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`))
	}))
	defer llm.Close()

	agent := testAgent(t, llm.URL, 2)
	agent.runTurn(t.Context(), "ping")
	if calls.Load() != 2 {
		t.Fatalf("model calls = %d", calls.Load())
	}
	for _, event := range agent.log.After(0) {
		if event.Type == protocol.TypeError {
			t.Fatalf("retried failure was shown: %s", event.Text)
		}
	}
	if !strings.Contains(eventsText(agent.log.After(0)), "pong") {
		t.Fatal("missing final answer")
	}
}

func TestPermanent400DoesNotRetry(t *testing.T) {
	quietRetrySleep(t)
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "bad request", http.StatusBadRequest)
	}))
	defer llm.Close()

	agent := testAgent(t, llm.URL, 2)
	agent.runTurn(t.Context(), "ping")
	if calls.Load() != 1 {
		t.Fatalf("model calls = %d", calls.Load())
	}
	var errors int
	for _, event := range agent.log.After(0) {
		if event.Type == protocol.TypeError {
			errors++
		}
	}
	if errors != 1 {
		t.Fatalf("error events = %d", errors)
	}
}

func TestCompletionRetriesSameViewAndNextRequestIncludesNewHistory(t *testing.T) {
	quietRetrySleep(t)
	var requests atomic.Int32
	var firstBody string
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		switch requests.Add(1) {
		case 1:
			firstBody = string(body)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case 2:
			if string(body) != firstBody {
				t.Error("transient retry changed request contents")
			}
			replyContext(w, "done")
		case 3:
			var request struct{ Messages []oaiMessage }
			if err := json.Unmarshal(body, &request); err != nil {
				t.Error(err)
			} else if *request.Messages[len(request.Messages)-1].Content != "new instruction" {
				t.Error("next completion reused a stale request view")
			}
			replyContext(w, "done")
		default:
			t.Error("unexpected completion request")
		}
	}))
	defer llm.Close()
	a := testAgent(t, llm.URL, 2)
	seedContext(t, a, 3, 16000)
	a.cfg.ContextTokens = 1000000
	if _, err := a.complete(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.appendInstruction("new instruction"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.complete(t.Context()); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 3 {
		t.Fatalf("got %d requests", requests.Load())
	}
}

func testAgent(t *testing.T, base string, steps int) *Agent {
	t.Helper()
	agent, err := New(Config{
		Workspace:     t.TempDir(),
		LLMBase:       base + "/v1",
		LLMToken:      "secret",
		Model:         "stub",
		MaxSteps:      steps,
		ContextTokens: 32000,
		BashTimeout:   time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	return agent
}

func TestStreamEmitsDeltasBeforeFinalAnswer(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		for _, chunk := range []string{
			`{"choices":[{"delta":{"reasoning_content":"think"}}]}`,
			`{"choices":[{"delta":{"content":"pon"}}]}`,
			`{"choices":[{"delta":{"content":"g"}}]}`,
		} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
			flusher.Flush()
		}
		_, _ = fmt.Fprintf(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer llm.Close()

	root := t.TempDir()
	agent, err := New(Config{
		Workspace:     root,
		LLMBase:       llm.URL + "/v1",
		LLMToken:      "secret",
		Model:         "stub",
		MaxSteps:      2,
		ContextTokens: 32000,
		BashTimeout:   time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	agent.runTurn(t.Context(), "ping")

	var content, reasoning string
	var assistantSeen bool
	for _, event := range agent.log.After(0) {
		if event.Type == protocol.TypeDelta {
			if assistantSeen {
				t.Fatal("delta arrived after the final answer")
			}
			if event.Name == "reasoning" {
				reasoning += event.Text
			}
			if event.Name == "content" {
				content += event.Text
			}
		}
		if event.Type == protocol.TypeAssistant {
			assistantSeen = true
			if event.Text != "pong" {
				t.Fatalf("assistant = %q", event.Text)
			}
		}
	}
	if content != "pong" || reasoning != "think" || !assistantSeen {
		t.Fatalf("content=%q reasoning=%q assistant=%v", content, reasoning, assistantSeen)
	}
}

func TestStreamedToolArgumentsReplayAsJSONString(t *testing.T) {
	var calls atomic.Int32
	var replayed []byte
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			chunks := []map[string]any{
				{"index": 0, "id": "c1", "type": "function", "function": map[string]any{"name": "list_dir", "arguments": ""}},
				{"index": 0, "function": map[string]any{"arguments": `{"path":"."}`}},
			}
			for _, call := range chunks {
				encoded, err := json.Marshal(map[string]any{
					"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{call}}}},
				})
				if err != nil {
					t.Errorf("marshal chunk: %v", err)
					return
				}
				fmt.Fprintf(w, "data: %s\n\n", encoded)
				flusher.Flush()
			}
			fmt.Fprintf(w, "data: [DONE]\n\n")
			flusher.Flush()
			return
		}
		replayed = body
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"done"}}]}`))
	}))
	defer llm.Close()

	agent := testAgent(t, llm.URL, 4)
	agent.runTurn(t.Context(), "list the directory")
	if calls.Load() != 2 {
		t.Fatalf("model calls = %d", calls.Load())
	}
	assertArgumentsJSONString(t, replayed, `{"path":"."}`)

	saved, err := os.ReadFile(filepath.Join(agent.cfg.Workspace, ".mika", "conversation.json"))
	if err != nil {
		t.Fatal(err)
	}
	var reloaded []oaiMessage
	if err := json.Unmarshal(saved, &reloaded); err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(reloaded)
	if err != nil {
		t.Fatal(err)
	}
	assertArgumentsJSONString(t, again, `{"path":"."}`)
}

func TestObjectArgumentsReloadAsJSONString(t *testing.T) {
	raw := []byte(`[{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"bash","arguments":{"command":"ls"}}}]}]`)
	var msgs []oaiMessage
	if err := json.Unmarshal(raw, &msgs); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(msgs)
	if err != nil {
		t.Fatal(err)
	}
	assertArgumentsJSONString(t, out, `{"command":"ls"}`)
}

func assertArgumentsJSONString(t *testing.T, raw []byte, want string) {
	t.Helper()
	var payload struct {
		Messages []struct {
			ToolCalls []struct {
				Function struct {
					Arguments json.RawMessage `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		var msgs []struct {
			ToolCalls []struct {
				Function struct {
					Arguments json.RawMessage `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		}
		if err2 := json.Unmarshal(raw, &msgs); err2 != nil {
			t.Fatalf("decode arguments: %v", err)
		}
		payload.Messages = msgs
	}
	var got string
	var found bool
	for _, msg := range payload.Messages {
		for _, call := range msg.ToolCalls {
			found = true
			if err := json.Unmarshal(call.Function.Arguments, &got); err != nil {
				t.Fatalf("arguments = %s, want JSON string", call.Function.Arguments)
			}
		}
	}
	if !found {
		t.Fatal("no tool call in payload")
	}
	if got != want {
		t.Fatalf("arguments = %q, want %q", got, want)
	}
}

func TestParseChatStreamAssemblesToolCall(t *testing.T) {
	body := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"ok"}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"list_dir","arguments":""}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{}"}}]}}]}`,
		`data: [DONE]`,
		"",
	}, "\n")
	var kinds []string
	msg, err := parseChatStream(strings.NewReader(body), func(kind, text string) {
		kinds = append(kinds, kind+":"+text)
	})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Content == nil || *msg.Content != "ok" {
		t.Fatalf("content = %#v", msg.Content)
	}
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Function.Name != "list_dir" || string(msg.ToolCalls[0].Function.Arguments) != "{}" {
		t.Fatalf("calls = %#v", msg.ToolCalls)
	}
	if !strings.Contains(strings.Join(kinds, ","), "content:ok") {
		t.Fatalf("deltas = %#v", kinds)
	}
}

func eventsText(events []protocol.Event) string {
	var b strings.Builder
	for _, event := range events {
		b.WriteString(event.Text)
		b.WriteByte('\n')
	}
	return b.String()
}
