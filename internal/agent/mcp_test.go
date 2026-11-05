package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"mika/internal/mcpclient"
	"mika/internal/protocol"
)

func TestTurnDiscoversAndExecutesMCPTools(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	var toolCalls atomic.Int32
	server.AddTool(&mcp.Tool{
		Name: "echo", Description: "Echo text",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}, "required": []string{"text"}},
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		toolCalls.Add(1)
		var args struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			return nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: args.Text + strings.Repeat("x", protocol.OutputLimitBytes*2)}}}, nil
	})
	remote := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	defer remote.Close()

	var requests atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []oaiMessage `json:"messages"`
			Tools    []struct {
				Function struct {
					Name       string         `json:"name"`
					Parameters map[string]any `json:"parameters"`
				} `json:"function"`
			} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		var alias string
		for _, tool := range request.Tools {
			if strings.HasPrefix(tool.Function.Name, "mcp__remote__echo_") {
				alias = tool.Function.Name
				if tool.Function.Parameters["type"] != "object" {
					t.Error("input schema lost")
				}
			}
		}
		// Work mode adds create_archive alongside the discovered MCP tool.
		if alias == "" || len(request.Tools) != len(toolSchemas)+2 {
			t.Error("MCP or built-in tools missing")
		}
		var msg oaiMessage
		if requests.Add(1)%2 == 1 {
			msg = oaiMessage{Role: "assistant", ToolCalls: []toolCall{{ID: "mcp-call", Type: "function", Function: functionCall{Name: alias, Arguments: `{"text":"MCP hello"}`}}}}
		} else {
			last := request.Messages[len(request.Messages)-1]
			var hasOutput bool
			if last.Content != nil {
				hasOutput = strings.Contains(*last.Content, "MCP hello")
				if strings.Contains(*last.Content, "Identical to the earlier tool result mcp-call") {
					for _, earlier := range request.Messages[:len(request.Messages)-1] {
						if earlier.Role == "tool" && earlier.ToolCallID == "mcp-call" && earlier.Content != nil && strings.Contains(*earlier.Content, "MCP hello") {
							hasOutput = true
						}
					}
				}
			}
			if last.Role != "tool" || last.ToolCallID != "mcp-call" || !hasOutput {
				t.Errorf("tool result not forwarded: %#v", last)
			}
			msg = oaiMessage{Role: "assistant", Content: strPtr("MCP finished")}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg}}})
	}))
	defer llm.Close()
	root := t.TempDir()
	a, err := New(Config{Workspace: root, LLMBase: llm.URL, LLMToken: "secret", ContextTokens: 32000, MCP: mcpclient.Config{Servers: map[string]mcpclient.ServerConfig{"remote": {Type: "http", URL: remote.URL}}}})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		a.runTurn(t.Context(), "use MCP echo")
	}
	if toolCalls.Load() != 2 || requests.Load() != 4 {
		t.Fatalf("tool calls=%d requests=%d", toolCalls.Load(), requests.Load())
	}
	var sawStatus, sawResult bool
	for _, event := range a.log.After(0) {
		if event.Type == protocol.TypeError {
			t.Fatal(event.Text)
		}
		if event.Type == protocol.TypeMCP && strings.Contains(event.Text, "已连接") {
			sawStatus = true
		}
		if event.Type == protocol.TypeToolResult && strings.HasPrefix(event.Name, "mcp__") {
			sawResult = true
			if event.OK == nil || !*event.OK || len(event.Output) > protocol.OutputLimitBytes+len("\n…[truncated]") || !strings.HasSuffix(event.Output, "[truncated]") || !strings.Contains(event.Output, "MCP hello") {
				t.Fatalf("result not capped/logged: %d bytes, ok=%v", len(event.Output), event.OK)
			}
		}
	}
	if !sawStatus || !sawResult || a.mcp != nil {
		t.Fatalf("missing events or session cleanup: %v %v %v", sawStatus, sawResult, a.mcp)
	}
	if _, err := a.contextMessages(); err != nil {
		t.Fatal(err)
	}
}

func TestMCPDefinitionsCountTowardContextBudget(t *testing.T) {
	messages := []oaiMessage{{Role: "user", Content: strPtr("hello")}}
	base := estimateRequest(messages)
	schemas := append([]map[string]any(nil), toolSchemas...)
	schemas = append(schemas, toolSchema("mcp__large", strings.Repeat("schema description ", 3000), map[string]any{}))
	if estimateRequestWithTools(messages, schemas) < base+10000 {
		t.Fatal("MCP schema tokens excluded from request estimate")
	}
}
