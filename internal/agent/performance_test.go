package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"mika/internal/websearch"
)

// Keep the gateway in memory so this measures local request preparation.
type benchmarkCompletionTransport struct{}

func (benchmarkCompletionTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"done"}}]}`)),
	}, nil
}

// Both paths include the same event writes and conversation saves. The simulated
// latency isolates scheduling; no model, search provider or Docker is involved.
func BenchmarkToolReadBatch(b *testing.B) {
	for _, parallel := range []bool{false, true} {
		name := "serial"
		if parallel {
			name = "parallel"
		}
		b.Run(name, func(b *testing.B) {
			a, err := New(Config{Workspace: b.TempDir()})
			if err != nil {
				b.Fatal(err)
			}
			a.tools.WebSearch = func(ctx context.Context, req websearch.Request) (websearch.Response, error) {
				timer := time.NewTimer(20 * time.Millisecond)
				defer timer.Stop()
				select {
				case <-timer.C:
					return websearch.Response{Query: req.Query}, nil
				case <-ctx.Done():
					return websearch.Response{}, ctx.Err()
				}
			}
			calls := batchSearchCalls(8)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				a.convo = a.convo[:1]
				if parallel {
					if failed, err := a.runToolCalls(b.Context(), calls); failed || err != nil {
						b.Fatalf("failed=%v err=%v", failed, err)
					}
				} else {
					for i := range calls {
						if failed, err := a.runToolCalls(b.Context(), calls[i:i+1]); failed || err != nil {
							b.Fatalf("failed=%v err=%v", failed, err)
						}
					}
				}
			}
		})
	}
}

func BenchmarkShellOutputCapture(b *testing.B) {
	chunk := []byte(strings.Repeat("x", 32<<10))
	for _, bounded := range []bool{false, true} {
		name := "unbounded"
		if bounded {
			name = "bounded"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var output io.Writer = &bytes.Buffer{}
				if bounded {
					output = &cappedOutput{limit: 32769}
				}
				for range 1024 {
					if _, err := output.Write(chunk); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}

func BenchmarkAgentComplete(b *testing.B) {
	a, err := New(Config{Workspace: b.TempDir(), LLMBase: "http://benchmark/v1", ContextTokens: 10000000})
	if err != nil {
		b.Fatal(err)
	}
	a.http = &http.Client{Transport: benchmarkCompletionTransport{}}
	a.convo = append(a.convo, oaiMessage{Role: "user", Content: strPtr("Inspect these results and continue.")})
	for i := 0; i < 100; i++ {
		id := fmt.Sprintf("call_%d", i)
		a.convo = append(a.convo,
			oaiMessage{Role: "assistant", ToolCalls: []toolCall{{ID: id, Type: "function", Function: functionCall{Name: "bash", Arguments: `{"command":"test"}`}}}},
			oaiMessage{Role: "tool", ToolCallID: id, Content: strPtr(fmt.Sprintf("result %d\n%s", i, strings.Repeat("log line\n", 3600)))},
		)
	}
	// Archives already exist during subsequent steps in a long tool loop.
	if _, err := a.contextMessages(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := a.complete(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStreamToolArguments(b *testing.B) {
	for _, size := range []int{32 << 10, 256 << 10} {
		b.Run(fmt.Sprintf("%dKiB", size>>10), func(b *testing.B) {
			var stream strings.Builder
			stream.WriteString("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"write_file\",\"arguments\":\"{\\\"content\\\":\\\"\"}}]}}]}\n")
			for i := 0; i < size; i += 64 {
				fmt.Fprintf(&stream, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":%q}}]}}]}\n", strings.Repeat("x", 64))
			}
			stream.WriteString("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"}\"}}]}}]}\ndata: [DONE]\n")
			input := stream.String()
			b.ReportAllocs()
			b.SetBytes(int64(size))
			b.ResetTimer()
			for b.Loop() {
				msg, err := parseChatStream(strings.NewReader(input), func(string, string) {})
				if err != nil || len(msg.ToolCalls) != 1 || len(msg.ToolCalls[0].Function.Arguments) != size+14 {
					b.Fatalf("invalid stream assembly: %v", err)
				}
			}
		})
	}
}
