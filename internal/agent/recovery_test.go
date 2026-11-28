package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"mika/internal/protocol"
)

func TestCompletionRecoveryDoesNotReplayCompletedWrite(t *testing.T) {
	quietRetrySleep(t)
	for _, failure := range []string{"truncated-stream", "malformed-json", "empty", "incomplete-tool", "stream-error", "json-error"} {
		t.Run(failure, func(t *testing.T) {
			var calls atomic.Int32
			llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch calls.Add(1) {
				case 1:
					io.WriteString(w, `{"choices":[{"message":{"tool_calls":[{"id":"write","function":{"name":"write_file","arguments":"{\"path\":\"result.txt\",\"content\":\"saved\"}"}}]}}]}`)
				case 2:
					switch failure {
					case "truncated-stream":
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"write_file\",\"arguments\":\"{\"}}]}}]}\n")
					case "malformed-json":
						io.WriteString(w, `{"choices":`)
					case "empty":
						io.WriteString(w, `{"choices":[{"message":{"content":""}}]}`)
					case "incomplete-tool":
						io.WriteString(w, `{"choices":[{"message":{"tool_calls":[{"function":{"name":"write_file","arguments":"{"}}]}}]}`)
					case "stream-error":
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, "data: {\"error\":{\"message\":\"upstream disconnected\"}}\n")
					case "json-error":
						io.WriteString(w, `{"error":{"message":"upstream disconnected"}}`)
					}
				default:
					var body struct{ Messages []oaiMessage }
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					last := body.Messages[len(body.Messages)-1]
					if last.Role != "tool" || last.ToolCallID != "write" || !strings.Contains(*last.Content, "wrote result.txt") {
						t.Error("recovery lost completed tool history")
					}
					io.WriteString(w, `{"choices":[{"message":{"content":"done"}}]}`)
				}
			}))
			defer llm.Close()
			a := testAgent(t, llm.URL, 8)
			a.runTurn(t.Context(), "write the result")
			if calls.Load() != 3 {
				t.Fatalf("requests = %d", calls.Load())
			}
			var writes, retries int
			for _, event := range a.log.After(0) {
				if event.Type == protocol.TypeError {
					t.Fatal(event.Text)
				}
				if event.Type == protocol.TypeToolCall {
					writes++
				}
				if event.Type == protocol.TypeRetry {
					retries++
				}
			}
			if writes != 1 || retries != 1 {
				t.Fatalf("writes=%d retries=%d", writes, retries)
			}
			if raw, err := os.ReadFile(filepath.Join(a.cfg.Workspace, "result.txt")); err != nil || string(raw) != "saved" {
				t.Fatalf("completed file lost: %q, %v", raw, err)
			}
		})
	}
}

func TestLiteIndexlessToolCallsExecuteAndReplay(t *testing.T) {
	var requests atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: "+`{"choices":[{"delta":{"tool_calls":[{"id":"a","type":"function","function":{"name":"list_dir","arguments":"{\"path\":\".\"}"}}]}}]}`+"\n")
			io.WriteString(w, "data: "+`{"choices":[{"finish_reason":"tool_calls","delta":{"tool_calls":[{"id":"b","type":"function","function":{"name":"list_dir","arguments":"{\"path\":\"src\"}"}}]}}]}`+"\ndata: [DONE]\n")
			return
		}
		var body struct{ Messages []oaiMessage }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if len(body.Messages) != 5 {
			t.Errorf("messages = %d, want system, user, assistant and two tool results", len(body.Messages))
		} else {
			calls := body.Messages[2].ToolCalls
			if len(calls) != 2 || calls[0].ID != "a" || calls[1].ID != "b" {
				t.Errorf("calls lost their identities: %+v", calls)
			}
			for i, id := range []string{"a", "b"} {
				result := body.Messages[3+i]
				if result.Role != "tool" || result.ToolCallID != id {
					t.Errorf("tool result %d = %+v", i, result)
				}
			}
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"done"}}]}`)
	}))
	defer llm.Close()
	a := testAgent(t, llm.URL, 4)
	if err := os.Mkdir(filepath.Join(a.cfg.Workspace, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	a.runTurn(t.Context(), "list both directories")
	var calls, results int
	for _, event := range a.log.After(0) {
		switch event.Type {
		case protocol.TypeError, protocol.TypeRetry:
			t.Fatalf("unexpected recovery: %+v", event)
		case protocol.TypeToolCall:
			calls++
		case protocol.TypeToolResult:
			results++
			if event.OK == nil || !*event.OK {
				t.Fatalf("tool failed: %+v", event)
			}
		}
	}
	if requests.Load() != 2 || calls != 2 || results != 2 {
		t.Fatalf("requests=%d calls=%d results=%d", requests.Load(), calls, results)
	}
}

func TestCodingToolFailureRecoveryIsBoundedAndModeSpecific(t *testing.T) {
	for _, mode := range []string{"work", "code"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					io.WriteString(w, `{"choices":[{"message":{"tool_calls":[{"id":"read","function":{"name":"read_file","arguments":"{\"path\":\"missing.txt\"}"}}]}}]}`)
					return
				}
				io.WriteString(w, `{"choices":[{"message":{"content":"cannot read the missing file"}}]}`)
			}))
			defer llm.Close()
			a := testAgent(t, llm.URL, 1) // Recovery must stay bounded across segments.
			a.cfg.Mode = mode
			a.runTurn(t.Context(), "read file", "alice/project")
			want := int32(2)
			if mode == "code" {
				want += maxToolRecoveryRetries
			}
			if calls.Load() != want {
				t.Fatalf("requests = %d, want %d", calls.Load(), want)
			}
			var users, reads, recovery int
			for _, event := range a.log.After(0) {
				if event.Type == protocol.TypeUser {
					users++
				}
				if event.Type == protocol.TypeToolCall {
					reads++
				}
				if event.Type == protocol.TypeRetry && event.Name == "tool" {
					recovery++
				}
			}
			if users != 1 || reads != 1 || recovery != int(want-2) {
				t.Fatalf("users=%d reads=%d recovery=%d", users, reads, recovery)
			}
			if !strings.Contains(*a.convo[0].Content, "alice/project") {
				t.Fatal("recovery lost selected repository")
			}
		})
	}
}

func TestCancelDuringRetryPreventsNextRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	prev := retrySleep
	retrySleep = func(ctx context.Context, _ time.Duration) error {
		cancel()
		return ctx.Err()
	}
	t.Cleanup(func() { retrySleep = prev })
	var requests atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "unavailable", 503)
	}))
	defer llm.Close()
	a := testAgent(t, llm.URL, 2)
	a.runTurn(ctx, "try")
	if requests.Load() != 1 {
		t.Fatalf("retried after cancellation: %d requests", requests.Load())
	}
	if !strings.Contains(eventsText(a.log.After(0)), "已停止") {
		t.Fatal("missing cancellation status")
	}
}

func TestStreamEndMarkersAndTruncation(t *testing.T) {
	for _, end := range []string{"data: [DONE]\n", "data: {\"choices\":[{\"finish_reason\":\"stop\",\"delta\":{}}]}\n", ""} {
		stream := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n" + end
		msg, err := parseChatStream(strings.NewReader(stream), func(string, string) {})
		if end == "" {
			if !errors.Is(err, io.ErrUnexpectedEOF) || !retryableCompletion(err) {
				t.Fatalf("truncation was accepted: %v", err)
			}
		} else if err != nil || msg.Content == nil || *msg.Content != "ok" {
			t.Fatalf("complete stream failed: %+v, %v", msg, err)
		}
	}
	stream := strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\ndata: {\"choices\":[],\"usage\":{\"total_tokens\":10}}\ndata: [DONE]\n")
	if _, err := parseChatStream(iotest.OneByteReader(stream), func(string, string) {}); err != nil || stream.Len() != 0 {
		t.Fatalf("stream stopped before trailing usage: remaining=%d, err=%v", stream.Len(), err)
	}
}

func TestCodingRecoveryFixesFileAndRetainsOriginalRequest(t *testing.T) {
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []oaiMessage }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if !strings.Contains(*body.Messages[0].Content, "## Coding mode") {
			t.Error("coding permissions missing from model instructions")
		}
		switch calls.Add(1) {
		case 1:
			io.WriteString(w, `{"choices":[{"message":{"tool_calls":[{"id":"read","function":{"name":"read_file","arguments":"{\"path\":\"new.txt\"}"}}]}}]}`)
		case 2:
			io.WriteString(w, `{"choices":[{"message":{"content":"file is missing"}}]}`)
		case 3:
			last := body.Messages[len(body.Messages)-1]
			if last.Content == nil || *last.Content != toolRecoveryPrompt || latestUser(body.Messages) != 1 {
				t.Error("recovery did not preserve the original user request for compression")
			}
			io.WriteString(w, `{"choices":[{"message":{"tool_calls":[{"id":"fix","function":{"name":"write_file","arguments":"{\"path\":\"new.txt\",\"content\":\"fixed\"}"}}]}}]}`)
		default:
			io.WriteString(w, `{"choices":[{"message":{"content":"fixed successfully"}}]}`)
		}
	}))
	defer llm.Close()
	cfg := Config{Mode: "code", Workspace: t.TempDir(), LLMBase: llm.URL, LLMToken: "secret", ContextTokens: 32000, MaxSteps: 8}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.runTurn(t.Context(), "create a file if missing")
	if raw, err := os.ReadFile(filepath.Join(cfg.Workspace, "new.txt")); err != nil || string(raw) != "fixed" {
		t.Fatalf("recovery did not repair file: %q, %v", raw, err)
	}
	if calls.Load() != 4 || a.toolRecovery.pending {
		t.Fatalf("recovery did not finish: requests=%d state=%+v", calls.Load(), a.toolRecovery)
	}
	restored, err := New(cfg)
	if err != nil || !strings.Contains(*restored.convo[0].Content, "## Coding mode") {
		t.Fatalf("restored task lost coding permissions: %v", err)
	}
}
