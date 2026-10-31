package mcpclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type binding struct {
	session *mcp.ClientSession
	name    string
	config  ServerConfig
}

// Client owns sessions for one user turn. Calls are never retried: a tool may
// have completed its side effects before the connection failed.
type Client struct {
	sessions []*mcp.ClientSession
	tools    map[string]binding
	Schemas  []map[string]any
}

// Open initializes each enabled server and discovers all pages of its tools.
// A failed server is reported without preventing other servers or local tools.
func Open(ctx context.Context, cfg Config, workspace string, report func(name, text string)) *Client {
	c := &Client{tools: make(map[string]binding)}
	for _, name := range cfg.names() {
		s := cfg.Servers[name]
		if s.Disabled || ctx.Err() != nil {
			continue
		}
		if report != nil {
			report(name, "正在连接 MCP 服务器 "+name+"…")
		}
		session, tools, err := discover(ctx, s, workspace)
		if err != nil {
			if report != nil {
				report(name, "MCP 服务器 "+name+" 不可用："+safeError(s, err))
			}
			continue
		}
		c.sessions = append(c.sessions, session)
		for _, tool := range tools {
			alias := toolName(name, tool.Name)
			c.tools[alias] = binding{session, tool.Name, s}
			c.Schemas = append(c.Schemas, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        alias,
					"description": fmt.Sprintf("[MCP %s / %s] %s", name, tool.Name, tool.Description),
					"parameters":  tool.InputSchema,
				},
			})
		}
		if report != nil {
			report(name, fmt.Sprintf("MCP 服务器 %s 已连接，%d 个工具", name, len(tools)))
		}
	}
	return c
}

func discover(ctx context.Context, s ServerConfig, workspace string) (*mcp.ClientSession, []*mcp.Tool, error) {
	initCtx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	var transport mcp.Transport
	if s.Type == "stdio" || s.Type == "" && s.URL == "" {
		// The process lives for the whole turn, not just the initialize timeout.
		cmd := exec.CommandContext(ctx, s.Command, s.Args...)
		cmd.Dir = workspace
		cmd.Env = commandEnv(workspace, s.Env)
		cmd.WaitDelay = time.Second
		transport = &mcp.CommandTransport{Command: cmd, TerminateDuration: 500 * time.Millisecond}
	} else {
		transport = &mcp.StreamableClientTransport{
			Endpoint: s.URL,
			HTTPClient: &http.Client{
				Transport: headerTransport{s.Headers},
				// Never forward configured credentials through redirects.
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			},
		}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "mika", Version: "1.0.0"}, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}})
	session, err := client.Connect(initCtx, transport, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("initialize: %w", err)
	}
	var tools []*mcp.Tool
	seen := make(map[string]bool)
	for tool, err := range session.Tools(initCtx, nil) {
		if err != nil {
			session.Close()
			return nil, nil, fmt.Errorf("tools/list: %w", err)
		}
		if tool == nil || tool.Name == "" || seen[tool.Name] || len(tools) >= 512 {
			session.Close()
			return nil, nil, fmt.Errorf("tools/list: invalid, duplicate or too many tools (maximum 512)")
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok || schema["type"] != "object" {
			session.Close()
			return nil, nil, fmt.Errorf("tools/list: tool input schema must be an object")
		}
		seen[tool.Name] = true
		tools = append(tools, tool)
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	return session, tools, nil
}

func (c *Client) Close() {
	if c == nil {
		return
	}
	for _, session := range c.sessions {
		_ = session.Close()
	}
}

func (c *Client) Has(name string) bool {
	if c == nil {
		return false
	}
	_, ok := c.tools[name]
	return ok
}

// Call preserves text and structured output, representing other content as
// JSON for the current text tool-result pipeline. The caller caps its output.
func (c *Client) Call(ctx context.Context, name, raw string) (string, bool) {
	b, ok := c.tools[name]
	if !ok {
		return "unknown MCP tool " + name, false
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &args); err != nil || args == nil {
		return "MCP tool arguments must be a JSON object", false
	}
	callCtx, cancel := context.WithTimeout(ctx, b.config.timeout())
	defer cancel()
	result, err := b.session.CallTool(callCtx, &mcp.CallToolParams{Name: b.name, Arguments: args})
	if err != nil {
		return "MCP tool call failed: " + safeError(b.config, err), false
	}
	var parts []string
	for _, content := range result.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			parts = append(parts, text.Text)
		} else {
			data, err := json.Marshal(content)
			if err != nil {
				return "encode MCP content: " + err.Error(), false
			}
			parts = append(parts, string(data))
		}
	}
	if result.StructuredContent != nil {
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			return "encode MCP structured content: " + err.Error(), false
		}
		parts = append(parts, string(data))
	}
	if len(parts) == 0 {
		parts = append(parts, "MCP tool returned no content")
	}
	return strings.Join(parts, "\n"), !result.IsError
}

type headerTransport struct{ headers map[string]string }

func (t headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	for key, value := range t.headers {
		copy.Header.Set(key, value)
	}
	return http.DefaultTransport.RoundTrip(copy)
}

// Only an explicit allowlist is inherited; task/model credentials and the
// configuration of other MCP servers never enter a child process's env.
func commandEnv(workspace string, extra map[string]string) []string {
	values := map[string]string{"HOME": workspace, "LANG": "C.UTF-8", "TERM": "xterm"}
	for _, key := range []string{"PATH", "SystemRoot", "WINDIR", "TMP", "TEMP"} {
		if value, ok := os.LookupEnv(key); ok {
			values[key] = value
		}
	}
	for key, value := range extra {
		values[key] = value
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		env = append(env, key+"="+values[key])
	}
	return env
}

func toolName(server, tool string) string {
	clean := func(s string, limit int) string {
		var out strings.Builder
		for _, r := range s {
			if out.Len() == limit {
				break
			}
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
				out.WriteRune(r)
			} else {
				out.WriteByte('_')
			}
		}
		return out.String()
	}
	hash := sha256.Sum256([]byte(server + "\x00" + tool))
	return "mcp__" + clean(server, 16) + "__" + clean(tool, 24) + "_" + hex.EncodeToString(hash[:6])
}

func safeError(s ServerConfig, err error) string {
	text := err.Error()
	secrets := []string{s.URL}
	for _, value := range s.Headers {
		secrets = append(secrets, value)
		if strings.HasPrefix(value, "Bearer ") {
			secrets = append(secrets, strings.TrimPrefix(value, "Bearer "))
		}
	}
	for _, value := range s.Env {
		secrets = append(secrets, value)
	}
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}
	return text
}
