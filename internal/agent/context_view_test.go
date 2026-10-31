package agent

import (
	"encoding/json"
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
)

func TestContextViewArchivesDeduplicatesAndRetrievesAfterRestore(t *testing.T) {
	ag := testAgent(t, "unused", 2)
	const latest = "保留用户请求原文以及所有约束"
	output := "START\n" + strings.Repeat("日志内容👋abc\n", 1200) + "\nERROR: useful final diagnostic"
	ag.convo = []oaiMessage{{Role: "system", Content: strPtr(systemPrompt)}, {Role: "user", Content: strPtr(latest)}}
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("call_%d", i)
		ag.convo = append(ag.convo,
			oaiMessage{Role: "assistant", ToolCalls: []toolCall{{ID: id, Type: "function", Function: functionCall{Name: "bash", Arguments: `{"command":"test"}`}}}},
			oaiMessage{Role: "tool", ToolCallID: id, Content: strPtr(output)},
		)
	}
	if err := ag.saveLocked(); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(ag.convo)
	view, err := ag.contextMessages()
	if err != nil {
		t.Fatal(err)
	}
	checkToolPairs(t, view)
	if *view[1].Content != latest || estimateRequest(view) >= estimateRequest(ag.convo)/4 {
		t.Fatal("context view lost the user request or failed to reduce repeated output")
	}
	if !strings.Contains(*view[len(view)-1].Content, "START") || !strings.Contains(*view[len(view)-1].Content, "useful final diagnostic") {
		t.Fatal("preview lost the beginning or final diagnostic")
	}
	if !strings.Contains(*view[3].Content, "Identical to the later tool result") {
		t.Fatal("repeated long results were not deduplicated")
	}
	after, _ := json.Marshal(ag.convo)
	if string(after) != string(before) {
		t.Fatal("request view changed the original transcript")
	}
	files, err := os.ReadDir(filepath.Join(ag.cfg.Workspace, ".mika", "tool-results"))
	if err != nil || len(files) != 1 {
		t.Fatalf("archive files=%v err=%v", files, err)
	}
	id := strings.TrimSuffix(files[0].Name(), ".txt")
	restored, err := New(ag.cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Retrieve all pages, including pages ending inside a multibyte character.
	var joined strings.Builder
	for offset := int64(0); offset < int64(len(output)); {
		page, ok := restored.tools.Run(t.Context(), "read_tool_result", fmt.Sprintf(`{"result_id":%q,"offset":%d,"limit":137}`, id, offset))
		if !ok || !utf8.ValidString(page) {
			t.Fatalf("archive page failed: %s", page)
		}
		var start, end, size, next int64
		if _, err := fmt.Sscanf(page, "[bytes %d..%d of %d; next_offset=%d]", &start, &end, &size, &next); err != nil || next <= offset {
			t.Fatalf("invalid page metadata: %q", page)
		}
		_, content, _ := strings.Cut(page, "\n")
		joined.WriteString(content)
		offset = next
	}
	if joined.String() != output {
		t.Fatal("paged archive retrieval lost or repeated bytes")
	}
}

func TestLargeWriteExecutesFullContentButSendsArchiveReference(t *testing.T) {
	content := strings.Repeat("console.log('hello');\n", 3000)
	// 系统提示词本身包含内置写作规则，比较时扣掉，只看本次请求真正新增的内容。
	promptTokens := estimateRequest([]oaiMessage{{Role: "system", Content: strPtr(systemPromptForSession())}})
	var requests atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := readContextRequest(t, r)
		if requests.Add(1) == 1 {
			args, _ := json.Marshal(map[string]string{"path": "app.js", "content": content})
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": oaiMessage{Role: "assistant", ToolCalls: []toolCall{{ID: "write", Type: "function", Function: functionCall{Name: "write_file", Arguments: functionArguments(args)}}}}}}})
			return
		}
		if len(request.Tools) == 0 || estimateRequest(request.Messages)-promptTokens > 4000 {
			t.Error("large write was resent in full or required an avoidable summary")
		}
		checkToolPairs(t, request.Messages)
		args := argumentString(request.Messages[2].ToolCalls[0].Function.Arguments)
		if !strings.Contains(args, "Historical write_file content omitted") || !strings.Contains(args, "result_id=") {
			t.Error("historical write lost the archive reference")
		}
		replyContext(w, "done")
	}))
	defer llm.Close()
	ag := testAgent(t, llm.URL, 3)
	ag.runTurn(t.Context(), "write app.js")
	got, err := os.ReadFile(filepath.Join(ag.cfg.Workspace, "app.js"))
	if err != nil || string(got) != content || requests.Load() != 2 {
		t.Fatalf("write content changed, err=%v requests=%d", err, requests.Load())
	}
	var args struct{ Content string }
	if err := json.Unmarshal([]byte(argumentString(ag.convo[2].ToolCalls[0].Function.Arguments)), &args); err != nil || args.Content != content {
		t.Fatal("request projection changed executed or saved write arguments")
	}
	if strings.Contains(eventsText(ag.log.After(0)), "上下文压缩") {
		t.Fatal("write contents required an unnecessary model summary")
	}
}

func TestWorkingBudgetDoesNotOverrideModelSummaryThreshold(t *testing.T) {
	var summaries atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := readContextRequest(t, r)
		if len(request.Tools) != 0 {
			t.Error("unexpected completion")
		}
		summaries.Add(1)
		replyContext(w, "Preserve the task and continue from the current state.")
	}))
	defer llm.Close()
	ag := testAgent(t, llm.URL, 2)
	ag.cfg.ContextTokens = 1000000
	ag.convo = []oaiMessage{{Role: "system", Content: strPtr(systemPrompt)}}
	for i := 0; i < 18; i++ {
		ag.convo = append(ag.convo,
			oaiMessage{Role: "user", Content: strPtr(fmt.Sprintf("earlier task %d", i))},
			oaiMessage{Role: "assistant", Content: strPtr(strings.Repeat("earlier explanation ", 300))},
		)
	}
	latest := oaiMessage{Role: "user", Content: strPtr("当前任务和约束不能丢失")}
	ag.convo = append(ag.convo, latest)
	changed, err := ag.compactContext(t.Context(), false)
	if err != nil || changed || summaries.Load() != 0 {
		t.Fatalf("working budget overrode model threshold: changed=%v err=%v summaries=%d", changed, err, summaries.Load())
	}
	if estimateRequest(ag.convo) < defaultWorkingContextTokens*4/5 || !reflect.DeepEqual(ag.convo[len(ag.convo)-1], latest) {
		t.Fatal("test must exceed the working budget while preserving the current request")
	}
	for _, tc := range []struct{ window, budget, want int }{
		{4096, 0, 4096}, {1000000, 0, 16000}, {1000000, 24000, 24000}, {32000, -1, 32000}, {-1, 16000, -1},
	} {
		ag.cfg.WorkingContextTokens = tc.budget
		if got := ag.workingContextLimit(tc.window); got != tc.want {
			t.Errorf("window=%d budget=%d got=%d want=%d", tc.window, tc.budget, got, tc.want)
		}
	}
}

func TestArchiveFailurePreservesOriginalConversation(t *testing.T) {
	ag := testAgent(t, "unused", 2)
	seedContext(t, ag, 1, 16000)
	before, _ := json.Marshal(ag.convo)
	if err := os.WriteFile(filepath.Join(ag.cfg.Workspace, ".mika", "tool-results"), []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ag.contextMessages(); err == nil {
		t.Fatal("archive failure was ignored")
	}
	after, _ := json.Marshal(ag.convo)
	if string(after) != string(before) {
		t.Fatal("failed archive changed the original history")
	}
}

func TestPreviewBudgetShortensOlderResultsAndRestoreUpdatesPrompt(t *testing.T) {
	ag := testAgent(t, "unused", 2)
	seedContext(t, ag, 100, 1500)
	view, err := ag.contextMessages()
	if err != nil {
		t.Fatal(err)
	}
	if estimateTextTokens(*view[3].Content) >= 300 || *view[len(view)-1].Content != *ag.convo[len(ag.convo)-1].Content {
		t.Fatal("preview allocation did not shorten older results while retaining recent results")
	}
	ag.cfg.WorkingContextTokens = -1
	view, err = ag.contextMessages()
	if err != nil || *view[3].Content != *ag.convo[3].Content {
		t.Fatalf("disabled allocation still shortened a result below its per-result limit: %v", err)
	}
	ag.convo[0].Content = strPtr("You are Mika, a coding agent inside a Linux container.\nOlder prompt.")
	if err := ag.saveLocked(); err != nil {
		t.Fatal(err)
	}
	restored, err := New(ag.cfg)
	if err != nil || *restored.convo[0].Content != systemPromptForSession() {
		t.Fatalf("restored task did not receive the current system prompt: %v", err)
	}
}

func TestReadFileRangesAndRejectsInvalidArchiveIDs(t *testing.T) {
	tools := Tools{Workspace: t.TempDir()}
	content := strings.Repeat("中文和emoji👋\n", 2000)
	if err := os.WriteFile(filepath.Join(tools.Workspace, "large.txt"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	page, ok := tools.Run(t.Context(), "read_file", `{"path":"large.txt","offset":2000,"limit":1000}`)
	if !ok || !utf8.ValidString(page) || !strings.Contains(page, "next_offset=") || len(page) > 1200 {
		t.Fatalf("invalid file page: ok=%v bytes=%d", ok, len(page))
	}
	for _, raw := range []string{
		`{"path":"large.txt","offset":-1}`, `{"path":"large.txt","limit":-1}`, `{"path":"large.txt","limit":24001}`,
	} {
		if out, ok := tools.Run(t.Context(), "read_file", raw); ok {
			t.Fatalf("invalid range accepted: %s", out)
		}
	}
	for _, id := range []string{"../conversation.json", strings.Repeat("g", 64), strings.Repeat("A", 64), ""} {
		raw, _ := json.Marshal(map[string]string{"result_id": id})
		if out, ok := tools.Run(t.Context(), "read_tool_result", string(raw)); ok {
			t.Fatalf("invalid archive ID accepted: %s", out)
		}
	}
}
