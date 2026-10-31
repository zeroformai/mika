package mcpclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// An independent wire fixture verifies legacy initialization, pagination,
// authentication, parameter forwarding and tool errors through the real SDK.
func TestHTTPDiscoveryAndCalls(t *testing.T) {
	var pages, calls, deletes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing configured authorization header")
			http.Error(w, "unauthorized", 401)
			return
		}
		if r.Method == "GET" {
			w.WriteHeader(405)
			return
		}
		if r.Method == "DELETE" {
			deletes.Add(1)
			w.WriteHeader(200)
			return
		}
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Cursor    string         `json:"cursor"`
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if len(request.ID) == 0 {
			w.WriteHeader(202)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "fixture-session")
		response := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		switch request.Method {
		case "initialize":
			response["result"] = map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "fixture", "version": "1"}}
		case "tools/list":
			pages.Add(1)
			name := "echo"
			result := map[string]any{}
			if request.Params.Cursor == "" {
				result["nextCursor"] = "page2"
			} else if request.Params.Cursor == "page2" {
				name = "fail"
			} else {
				t.Errorf("unexpected cursor %q", request.Params.Cursor)
			}
			result["tools"] = []any{map[string]any{"name": name, "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}}}}
			response["result"] = result
		case "tools/call":
			calls.Add(1)
			response["result"] = map[string]any{"content": []any{map[string]any{"type": "text", "text": request.Params.Arguments["text"]}}, "structuredContent": map[string]any{"received": true}, "isError": request.Params.Name == "fail"}
		default:
			response["error"] = map[string]any{"code": -32601, "message": "method not found"}
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()
	cfg := Config{Servers: map[string]ServerConfig{
		"a":        {Type: "http", URL: server.URL, Headers: map[string]string{"Authorization": "Bearer test-token"}},
		"b":        {Type: "http", URL: server.URL, Headers: map[string]string{"Authorization": "Bearer test-token"}},
		"disabled": {Disabled: true, URL: "http://127.0.0.1:1"},
	}}
	client := Open(t.Context(), cfg, t.TempDir(), nil)
	defer client.Close()
	if len(client.Schemas) != 4 || pages.Load() != 4 {
		t.Fatalf("schemas=%d pages=%d", len(client.Schemas), pages.Load())
	}
	for _, name := range []string{"a", "b"} {
		output, ok := client.Call(t.Context(), toolName(name, "echo"), `{"text":"你好"}`)
		if !ok || !strings.Contains(output, "你好") || !strings.Contains(output, `"received":true`) {
			t.Fatalf("call: %v %s", ok, output)
		}
	}
	if output, ok := client.Call(t.Context(), toolName("a", "fail"), `{"text":"tool failed"}`); ok || !strings.Contains(output, "tool failed") {
		t.Fatalf("isError lost: %v %s", ok, output)
	}
	for _, raw := range []string{`null`, `[]`, `{`} {
		if _, ok := client.Call(t.Context(), toolName("a", "echo"), raw); ok {
			t.Fatalf("invalid arguments accepted: %s", raw)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("calls=%d; invalid requests reached server or calls retried", calls.Load())
	}
	client.Close()
	if deletes.Load() != 2 {
		t.Fatalf("sessions not closed: %d", deletes.Load())
	}
}

func fixtureServer() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{Name: "env", InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: os.Getenv("MCP_TEST_VALUE") + "|" + os.Getenv("MIKA_LLM_TOKEN") + "|" + os.Getenv("OPENAI_API_KEY")}}}, nil
	})
	server.AddTool(&mcp.Tool{Name: "wait", InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	return server
}

func TestStdioHelper(t *testing.T) {
	if os.Getenv("MCP_STDIO_HELPER") != "1" {
		return
	}
	if err := fixtureServer().Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		os.Exit(2)
	}
	// Avoid the test runner's PASS line contaminating protocol stdout.
	os.Exit(0)
}

func TestStdioIsolationAndCancellation(t *testing.T) {
	t.Setenv("MIKA_LLM_TOKEN", "task-secret")
	t.Setenv("OPENAI_API_KEY", "model-secret")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Servers: map[string]ServerConfig{
		"broken": {Type: "stdio", Command: "mika-missing-mcp-executable"},
		"local":  {Type: "stdio", Command: exe, Args: []string{"-test.run=^TestStdioHelper$"}, Env: map[string]string{"MCP_STDIO_HELPER": "1", "MCP_TEST_VALUE": "configured"}},
	}}
	var messages []string
	client := Open(t.Context(), cfg, t.TempDir(), func(name, text string) { messages = append(messages, text) })
	defer client.Close()
	if len(client.Schemas) != 2 || !strings.Contains(strings.Join(messages, "\n"), "broken 不可用") {
		t.Fatalf("discovery: %#v %v", client.Schemas, messages)
	}
	output, ok := client.Call(t.Context(), toolName("local", "env"), `{}`)
	if !ok || output != "configured||" {
		t.Fatalf("credentials inherited or configured env lost: %v %s", ok, output)
	}
	ctx, cancel := context.WithCancel(t.Context())
	timer := time.AfterFunc(50*time.Millisecond, cancel)
	defer timer.Stop()
	start := time.Now()
	if output, ok := client.Call(ctx, toolName("local", "wait"), `{}`); ok || !strings.Contains(output, "canceled") {
		t.Fatalf("cancellation: %v %s", ok, output)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("canceled tool did not return promptly")
	}
	// Cancellation of a call must not close the session used by later calls.
	if _, ok := client.Call(t.Context(), toolName("local", "env"), `{}`); !ok {
		t.Fatal("session lost after cancellation")
	}
}

func TestToolNamesAreStableUniqueAndProviderSafe(t *testing.T) {
	seen := map[string]bool{}
	valid := regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	for _, pair := range [][2]string{{"a__b", "c"}, {"a", "b__c"}, {"server", "工具/读"}, {"server", "___"}, {strings.Repeat("x", 64), strings.Repeat("y", 200)}} {
		name := toolName(pair[0], pair[1])
		if !valid.MatchString(name) || seen[name] || name != toolName(pair[0], pair[1]) {
			t.Fatalf("unsafe or colliding name %q", name)
		}
		seen[name] = true
	}
}

func TestHTTPDoesNotForwardHeadersThroughRedirects(t *testing.T) {
	var leaked atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Store(true) }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 307) }))
	defer source.Close()
	client := Open(t.Context(), Config{Servers: map[string]ServerConfig{"redirect": {Type: "http", URL: source.URL, Headers: map[string]string{"X-Api-Key": "secret"}}}}, t.TempDir(), nil)
	defer client.Close()
	if leaked.Load() || len(client.Schemas) != 0 {
		t.Fatal("redirect followed with configured credentials")
	}
}

func TestErrorsRedactConfiguredCredentials(t *testing.T) {
	s := ServerConfig{URL: "https://example.com?key=secret", Headers: map[string]string{"Authorization": "Bearer abc"}, Env: map[string]string{"KEY": "xyz"}}
	got := safeError(s, fmt.Errorf("%s Bearer abc abc xyz", s.URL))
	if strings.Contains(got, "secret") || strings.Contains(got, "abc") || strings.Contains(got, "xyz") {
		t.Fatal(got)
	}
}
