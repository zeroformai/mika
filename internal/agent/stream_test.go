package agent

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestStreamInterleavesLargeToolArguments(t *testing.T) {
	wantArgs := []string{`{"content":"` + strings.Repeat("中文👋", 8000) + `"}`, `{"path":"main.go"}`}
	var stream strings.Builder
	chunk := func(delta any) {
		raw, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": delta}}})
		if err != nil {
			t.Fatal(err)
		}
		stream.WriteString("data: " + string(raw) + "\r\n\r\n")
	}
	callChunk := func(index int, id, name, args string) {
		chunk(map[string]any{"tool_calls": []any{map[string]any{
			"index": index, "id": id, "type": "function",
			"function": map[string]any{"name": name, "arguments": args},
		}}})
	}
	callChunk(3, "write", "write_", "")
	callChunk(0, "read", "read_", "")
	callChunk(3, "", "file", "")
	callChunk(0, "", "file", "")
	// Split on rune boundaries while interleaving different call indices.
	args := [][]rune{[]rune(wantArgs[0]), []rune(wantArgs[1])}
	for offset := 0; offset < len(args[0]); offset += 17 {
		callChunk(3, "", "", string(args[0][offset:min(offset+17, len(args[0]))]))
		if offset < len(args[1]) {
			callChunk(0, "", "", string(args[1][offset:min(offset+17, len(args[1]))]))
		}
	}
	stream.WriteString("data: [DONE]\r\n")
	msg, err := parseChatStream(strings.NewReader(stream.String()), func(string, string) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.ToolCalls) != 2 {
		t.Fatalf("got %d calls", len(msg.ToolCalls))
	}
	for i, want := range []struct{ id, name string }{{"write", "write_file"}, {"read", "read_file"}} {
		got := msg.ToolCalls[i]
		if got.ID != want.id || got.Type != "function" || got.Function.Name != want.name || string(got.Function.Arguments) != wantArgs[i] {
			t.Fatalf("call %d lost its identity, order, name or arguments", i)
		}
	}
}

func TestStreamAcceptsCompleteMessageToolCalls(t *testing.T) {
	want := oaiMessage{Role: "assistant", Content: strPtr("reading"), ToolCalls: []toolCall{
		{ID: "a", Type: "function", Function: functionCall{Name: "read_file", Arguments: `{"path":"中文.go"}`}},
		{ID: "b", Type: "function", Function: functionCall{Name: "list_dir", Arguments: `{}`}},
	}}
	raw, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": want}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseChatStream(strings.NewReader("data: "+string(raw)+"\ndata: [DONE]\n"), func(string, string) {})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("complete message changed: %+v, err=%v", got, err)
	}
}
