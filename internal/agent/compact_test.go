package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"mika/internal/protocol"
)

type contextRequest struct {
	Messages  []oaiMessage    `json:"messages"`
	Tools     json.RawMessage `json:"tools"`
	Stream    bool            `json:"stream"`
	MaxTokens int             `json:"max_tokens"`
}

func readContextRequest(t *testing.T, r *http.Request) contextRequest {
	t.Helper()
	var request contextRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		t.Errorf("decode request: %v", err)
	}
	if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer secret" {
		t.Errorf("request path=%q authorization=%q", r.URL.Path, r.Header.Get("Authorization"))
	}
	return request
}

func replyContext(w http.ResponseWriter, text string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []any{map[string]any{"message": oaiMessage{Role: "assistant", Content: strPtr(text)}}},
	})
}

func seedContext(t *testing.T, ag *Agent, count, width int) {
	t.Helper()
	ag.convo = []oaiMessage{
		{Role: "system", Content: strPtr(systemPrompt)},
		{Role: "user", Content: strPtr("修复计算器；保留用户的文件，不要删除工作区。")},
	}
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("history_%d", i)
		ag.convo = append(ag.convo,
			oaiMessage{Role: "assistant", ToolCalls: []toolCall{{ID: id, Type: "function", Function: functionCall{Name: "read_file", Arguments: `{"path":"main.go"}`}}}},
			oaiMessage{Role: "tool", ToolCallID: id, Content: strPtr(fmt.Sprintf("Result %d: ", i) + strings.Repeat("x", width))},
		)
	}
	if err := ag.saveLocked(); err != nil {
		t.Fatal(err)
	}
}

func checkToolPairs(t *testing.T, messages []oaiMessage) {
	t.Helper()
	pending := map[string]bool{}
	for _, msg := range messages {
		if msg.Role != "tool" && len(pending) > 0 {
			t.Errorf("message %q interrupts pending tool results: %v", msg.Role, pending)
		}
		for _, call := range msg.ToolCalls {
			pending[call.ID] = true
		}
		if msg.Role == "tool" {
			if !pending[msg.ToolCallID] {
				t.Errorf("orphan tool result: %s", msg.ToolCallID)
			}
			delete(pending, msg.ToolCallID)
		}
	}
	if len(pending) > 0 {
		t.Errorf("missing tool results: %v", pending)
	}
}

func TestAutoCompactPersistsAndRetainsRecentHistory(t *testing.T) {
	var summaries, completions atomic.Int32
	const summary = "修复计算器，已检查 main.go，保留用户文件，接下来运行测试。"
	const latest = "继续修复，保留所有文件。"
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := readContextRequest(t, r)
		if len(request.Tools) == 0 {
			summaries.Add(1)
			if request.Stream || request.MaxTokens <= 0 || request.Messages[0].Content == nil || *request.Messages[0].Content != summaryPrompt {
				t.Errorf("invalid summary request: %+v", request)
			}
			if estimateMessages(request.Messages)+request.MaxTokens > 4096*3/4 {
				t.Error("summary request exceeded its input/output budget")
			}
			replyContext(w, summary)
			return
		}
		completions.Add(1)
		messages := request.Messages
		if len(messages) < 4 || !isSummary(messages[1]) || *messages[0].Content != systemPrompt || *messages[len(messages)-1].Content != latest {
			t.Errorf("bad compacted request: %+v", messages)
		}
		if estimateRequest(messages) >= 4096*4/5 {
			t.Error("compacted request still exceeds trigger")
		}
		checkToolPairs(t, messages)
		replyContext(w, "已完成")
	}))
	defer llm.Close()
	ag := testAgent(t, llm.URL, 2)
	ag.cfg.ContextTokens = 4096
	seedContext(t, ag, 8, 1500)
	ag.runTurn(t.Context(), latest)
	if summaries.Load() == 0 || completions.Load() != 1 {
		t.Fatalf("summaries=%d completions=%d", summaries.Load(), completions.Load())
	}
	var sawDone, sawContext bool
	for _, event := range ag.log.After(0) {
		if event.Type == protocol.TypeError {
			t.Fatalf("turn failed: %s", event.Text)
		}
		if (event.Type == protocol.TypeDelta || event.Type == protocol.TypeAssistant) && strings.Contains(event.Text, summary) {
			t.Fatal("internal summary leaked as an assistant response")
		}
		sawDone = sawDone || event.Type == protocol.TypeDone
		sawContext = sawContext || event.Type == protocol.TypeContext && event.Name == "done"
	}
	if !sawDone || !sawContext {
		t.Fatalf("done=%v context=%v", sawDone, sawContext)
	}
	restored, err := New(ag.cfg)
	if err != nil {
		t.Fatal(err)
	}
	// 恢复时会升级系统提示词，其余历史必须原样保留。
	if *restored.convo[0].Content != systemPromptForSession() || !reflect.DeepEqual(restored.convo[1:], ag.convo[1:]) || !reflect.DeepEqual(restored.log.After(0), ag.log.After(0)) {
		t.Fatal("restoring the task lost compacted history or original events")
	}
}

func TestCompactDuringToolLoopPreservesUserAndMultipleToolResults(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		readContextRequest(t, r)
		replyContext(w, "已读取文件，继续修复。")
	}))
	defer llm.Close()
	ag := testAgent(t, llm.URL, 2)
	ag.cfg.ContextTokens = 4096
	seedContext(t, ag, 8, 1500)
	user := ag.convo[1]
	ag.convo = append(ag.convo,
		oaiMessage{Role: "assistant", ToolCalls: []toolCall{
			{ID: "recent_a", Type: "function", Function: functionCall{Name: "list_dir", Arguments: "{}"}},
			{ID: "recent_b", Type: "function", Function: functionCall{Name: "read_file", Arguments: `{"path":"test.go"}`}},
		}},
		oaiMessage{Role: "tool", ToolCallID: "recent_a", Content: strPtr("main.go test.go")},
		oaiMessage{Role: "tool", ToolCallID: "recent_b", Content: strPtr("package main")},
		oaiMessage{Role: "user", Content: strPtr(continuePrompt)},
	)
	wantTail := append([]oaiMessage(nil), ag.convo[len(ag.convo)-4:]...)
	changed, err := ag.compactContext(t.Context(), false)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if !reflect.DeepEqual(ag.convo[2], user) || !reflect.DeepEqual(ag.convo[len(ag.convo)-4:], wantTail) {
		t.Fatal("original user constraints or latest tool results changed")
	}
	checkToolPairs(t, ag.convo)
}

func TestShortOrDisabledContextDoesNotSummarize(t *testing.T) {
	for _, limit := range []int{32000, -1} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			var calls atomic.Int32
			llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				request := readContextRequest(t, r)
				calls.Add(1)
				if len(request.Tools) == 0 {
					t.Error("unexpected summary request")
				}
				replyContext(w, "done")
			}))
			defer llm.Close()
			ag := testAgent(t, llm.URL, 2)
			ag.cfg.ContextTokens = limit
			if limit < 0 {
				seedContext(t, ag, 8, 15000)
			}
			ag.runTurn(t.Context(), "ping")
			if calls.Load() != 1 {
				t.Fatalf("requests = %d", calls.Load())
			}
		})
	}
}

func TestCompactFailureLeavesConversationUntouched(t *testing.T) {
	quietRetrySleep(t)
	for _, failure := range []string{"503", "empty", "tool", "oversized"} {
		t.Run(failure, func(t *testing.T) {
			var calls atomic.Int32
			llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				readContextRequest(t, r)
				calls.Add(1)
				switch failure {
				case "503":
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
				case "empty":
					replyContext(w, " ")
				case "tool":
					_, _ = w.Write([]byte(`{"choices":[{"message":{"tool_calls":[{"id":"bad","type":"function","function":{"name":"bash","arguments":"{}"}}]}}]}`))
				case "oversized":
					replyContext(w, strings.Repeat("x", 10000))
				}
			}))
			defer llm.Close()
			ag := testAgent(t, llm.URL, 2)
			ag.cfg.ContextTokens = 4096
			seedContext(t, ag, 8, 1500)
			before, _ := json.Marshal(ag.convo)
			path := filepath.Join(ag.cfg.Workspace, ".mika", "conversation.json")
			savedBefore, _ := os.ReadFile(path)
			changed, err := ag.compactContext(t.Context(), false)
			if err == nil || changed {
				t.Fatalf("changed=%v err=%v", changed, err)
			}
			after, _ := json.Marshal(ag.convo)
			savedAfter, _ := os.ReadFile(path)
			if string(before) != string(after) || string(savedBefore) != string(savedAfter) {
				t.Fatal("failed compaction changed conversation")
			}
			wantCalls := int32(1)
			if failure == "503" {
				wantCalls = maxCompletionRetries + 1
			}
			if calls.Load() != wantCalls {
				t.Fatalf("requests=%d want=%d", calls.Load(), wantCalls)
			}
		})
	}
}

func TestCancelCompactionKeepsOriginalHistory(t *testing.T) {
	started := make(chan struct{})
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		readContextRequest(t, r)
		close(started)
		<-r.Context().Done()
	}))
	defer llm.Close()
	ag := testAgent(t, llm.URL, 2)
	ag.cfg.ContextTokens = 4096
	seedContext(t, ag, 8, 1500)
	before, _ := json.Marshal(ag.convo)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, err := ag.compactContext(ctx, false)
		finished <- err
	}()
	<-started
	cancel()
	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel err = %v", err)
	}
	after, _ := json.Marshal(ag.convo)
	if string(before) != string(after) {
		t.Fatal("cancel changed history")
	}
}

func TestContextOverflowCompactsThenRetriesOnce(t *testing.T) {
	var completions, summaries atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := readContextRequest(t, r)
		if len(request.Tools) == 0 {
			summaries.Add(1)
			replyContext(w, "已检查 main.go，接下来测试。")
			return
		}
		if completions.Add(1) == 1 {
			http.Error(w, `{"error":{"code":"context_length_exceeded","message":"maximum context length"}}`, http.StatusBadRequest)
			return
		}
		if !isSummary(request.Messages[1]) {
			t.Error("overflow retry used the original context")
		}
		replyContext(w, "continued after compaction")
	}))
	defer llm.Close()
	ag := testAgent(t, llm.URL, 2)
	seedContext(t, ag, 4, 900)
	ag.runTurn(t.Context(), "continue")
	if completions.Load() != 2 || summaries.Load() == 0 {
		t.Fatalf("completions=%d summaries=%d", completions.Load(), summaries.Load())
	}
	if !strings.Contains(eventsText(ag.log.After(0)), "continued after compaction") {
		t.Fatal("overflow recovery did not finish the turn")
	}
}

func TestRepeatedOverflowStopsAfterRecovery(t *testing.T) {
	var completions atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := readContextRequest(t, r)
		if len(request.Tools) == 0 {
			replyContext(w, "A brief summary.")
			return
		}
		completions.Add(1)
		http.Error(w, "context_length_exceeded", http.StatusBadRequest)
	}))
	defer llm.Close()
	ag := testAgent(t, llm.URL, 2)
	seedContext(t, ag, 4, 900)
	ag.runTurn(t.Context(), "continue")
	if completions.Load() != 2 {
		t.Fatalf("recovery kept retrying: %d requests", completions.Load())
	}
	var failures, done int
	for _, event := range ag.log.After(0) {
		if event.Type == protocol.TypeError {
			failures++
		}
		if event.Type == protocol.TypeDone {
			done++
		}
	}
	if failures != 1 || done != 1 {
		t.Fatalf("failures=%d done=%d", failures, done)
	}
}

func TestRepeatedCompactionMergesPreviousSummaryAndHidesSummaryStream(t *testing.T) {
	var calls atomic.Int32
	const first = "Earlier decisions and completed tests."
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := readContextRequest(t, r)
		n := calls.Add(1)
		if n == 1 && !strings.Contains(*request.Messages[1].Content, first) {
			t.Error("previous summary was lost")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"Merged summary."}}]}`)
		_, _ = fmt.Fprintln(w, "data: [DONE]")
	}))
	defer llm.Close()
	ag := testAgent(t, llm.URL, 2)
	ag.cfg.ContextTokens = 4096
	seedContext(t, ag, 8, 1500)
	ag.convo = append(ag.convo[:1], append([]oaiMessage{{Role: "assistant", Content: strPtr(summaryPrefix + first)}}, ag.convo[1:]...)...)
	changed, err := ag.compactContext(t.Context(), false)
	if !changed || err != nil {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	count := 0
	for _, msg := range ag.convo {
		if isSummary(msg) {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("summaries accumulated: %d", count)
	}
	for _, event := range ag.log.After(0) {
		if event.Type == protocol.TypeDelta || event.Type == protocol.TypeAssistant {
			t.Fatalf("summary stream leaked: %+v", event)
		}
	}
}

func TestContextEstimateCountsArgumentsAndChinese(t *testing.T) {
	base := estimateRequest([]oaiMessage{{Role: "assistant"}})
	withArgs := estimateRequest([]oaiMessage{{Role: "assistant", ToolCalls: []toolCall{{Function: functionCall{Arguments: functionArguments(strings.Repeat("x", 9000))}}}}})
	if withArgs-base < 3000 {
		t.Fatalf("large tool arguments were not counted: %d", withArgs-base)
	}
	text := strings.Repeat("你好👋abc", 100)
	var joined strings.Builder
	for remaining := text; remaining != ""; {
		chunk, rest := takeTokenPrefix(remaining, 17)
		if chunk == "" || !utf8.ValidString(chunk) || estimateTextTokens(chunk) > 17 {
			t.Fatalf("invalid chunk %q", chunk)
		}
		joined.WriteString(chunk)
		remaining = rest
	}
	if joined.String() != text || estimateTextTokens("你好") != 4 {
		t.Fatal("UTF-8 transcript changed or Chinese was undercounted")
	}
}

func TestSingleOversizedToolResultUsesPreviewBeforeSummary(t *testing.T) {
	// Leave room for built-in tool schemas, including work mode ZIP delivery,
	// while keeping the unabridged tool result larger than the model window.
	const windowTokens = 6144
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := readContextRequest(t, r)
		calls.Add(1)
		var schemas []map[string]any
		if err := json.Unmarshal(request.Tools, &schemas); err != nil {
			t.Error(err)
			return
		}
		if len(schemas) == 0 || estimateRequestWithTools(request.Messages, schemas) >= windowTokens*4/5 {
			t.Error("oversized result did not use a bounded request preview")
		}
		checkToolPairs(t, request.Messages)
		replyContext(w, "已读取 main.go，继续修复计算器。")
	}))
	defer llm.Close()
	ag := testAgent(t, llm.URL, 2)
	ag.cfg.ContextTokens = windowTokens
	seedContext(t, ag, 1, 16000)
	user := ag.convo[1]
	changed, err := ag.compactContext(t.Context(), false)
	if err != nil || changed || len(ag.convo) != 4 {
		t.Fatalf("changed=%v err=%v messages=%d", changed, err, len(ag.convo))
	}
	if _, err := ag.completeOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || !reflect.DeepEqual(ag.convo[1], user) || len(*ag.convo[3].Content) < 16000 {
		t.Fatal("preview lost the original request/result or requested an unnecessary summary")
	}
	checkToolPairs(t, ag.convo)
}

func TestSummaryOverflowShrinksChunksWithoutLosingTranscript(t *testing.T) {
	var rejected, accepted atomic.Int32
	var transcript strings.Builder
	const separator = "Next earlier transcript chunk (serialized messages; may start or end within a message):\n"
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := readContextRequest(t, r)
		if estimateMessages(request.Messages)+request.MaxTokens > 1700 {
			rejected.Add(1)
			http.Error(w, "context_length_exceeded", http.StatusBadRequest)
			return
		}
		if accepted.Add(1) > 1 && !strings.Contains(*request.Messages[1].Content, "Previous summary:\ncompact") {
			t.Error("previous chunk summary was not carried forward")
		}
		_, chunk, found := strings.Cut(*request.Messages[1].Content, separator)
		if !found {
			t.Error("transcript separator missing")
		}
		transcript.WriteString(chunk)
		replyContext(w, "compact")
	}))
	defer llm.Close()
	ag := testAgent(t, llm.URL, 2)
	seedContext(t, ag, 4, 1600)
	summary, err := ag.summarizeContext(t.Context(), ag.convo[1:], 8192)
	if err != nil || summary != "compact" || rejected.Load() < 2 || accepted.Load() < 2 {
		t.Fatalf("summary=%q err=%v rejected=%d accepted=%d", summary, err, rejected.Load(), accepted.Load())
	}
	want, _ := json.Marshal(ag.convo[1:])
	if transcript.String() != string(want) {
		t.Fatal("shrinking chunks lost or duplicated transcript data")
	}
}

func TestCompactionSaveFailureKeepsMemoryAndSavedHistory(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		readContextRequest(t, r)
		replyContext(w, "Summary.")
	}))
	defer llm.Close()
	ag := testAgent(t, llm.URL, 2)
	ag.cfg.ContextTokens = 4096
	seedContext(t, ag, 8, 1500)
	before, _ := json.Marshal(ag.convo)
	path := filepath.Join(ag.cfg.Workspace, ".mika", "conversation.json")
	savedBefore, _ := os.ReadFile(path)
	// An invalid state directory makes the commit fail on Windows and Linux.
	ag.cfg.Workspace = t.TempDir()
	if err := os.WriteFile(filepath.Join(ag.cfg.Workspace, ".mika"), []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := ag.compactContext(t.Context(), false)
	if changed || err == nil || !strings.Contains(err.Error(), "保存压缩上下文失败") {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	after, _ := json.Marshal(ag.convo)
	savedAfter, _ := os.ReadFile(path)
	if string(before) != string(after) || string(savedBefore) != string(savedAfter) {
		t.Fatal("failed save replaced the original conversation")
	}
	events := ag.log.After(0)
	if events[len(events)-1].Type != protocol.TypeContext || events[len(events)-1].Name != "error" {
		t.Fatal("failed save left the UI showing compaction in progress")
	}
}
