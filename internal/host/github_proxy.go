package host

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"mika/internal/mcpclient"
)

// GitHub is a reserved per-account connection. Never fall back to the old
// administrator credential, including when the user has not connected GitHub.
func taskMCPConfig(raw string, spec StartSpec) (string, error) {
	cfg, err := mcpclient.Parse([]byte(raw))
	if err != nil {
		return "", err
	}
	for name, server := range cfg.Servers {
		endpoint, _ := url.Parse(server.URL)
		if strings.EqualFold(name, "github") || endpoint != nil && strings.EqualFold(endpoint.Hostname(), "api.githubcopilot.com") {
			delete(cfg.Servers, name)
		}
	}
	if spec.GitHubEnabled {
		base := strings.TrimSuffix(spec.LLMBase, "/llm/v1")
		cfg.Servers["github"] = mcpclient.ServerConfig{
			Type: "http", URL: base + "/github/mcp", TimeoutSeconds: 60,
			Headers: map[string]string{"Authorization": "Bearer " + spec.Token},
		}
	}
	data, err := json.Marshal(cfg)
	if err == nil {
		_, err = mcpclient.Parse(data)
	}
	return string(data), err
}

func (s *Server) proxyGitHub(w http.ResponseWriter, r *http.Request) {
	task, ok := s.modelTask(w, r)
	if !ok {
		return
	}
	if r.Method != "POST" && r.Method != "GET" && r.Method != "DELETE" {
		w.Header().Set("Allow", "POST, GET, DELETE")
		http.Error(w, "method not allowed", 405)
		return
	}
	connection, err := s.githubConnection(task.UserID)
	if err != nil {
		writeJSON(w, 403, map[string]string{"error": "请在设置中连接自己的 GitHub 账号"})
		return
	}
	token, err := s.openGitHub("token:"+task.UserID, connection.Token)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "GitHub 授权无法读取，请重新连接"})
		return
	}
	// Session ids are encrypted and bound to this task and credential revision.
	// A task cannot replay another task's upstream session, or its own old one
	// after disconnect/reconnect or an account switch.
	revision := sha256.Sum256(connection.Token)
	aad := fmt.Sprintf("mcp:%s:%s:%x", task.ID, task.Token, revision)
	var sessionID string
	if value := r.Header.Get("Mcp-Session-Id"); value != "" {
		data, decodeErr := base64.RawURLEncoding.DecodeString(value)
		if decodeErr != nil || len(value) > 16384 {
			http.Error(w, "invalid MCP session", 400)
			return
		}
		plain, openErr := s.openGitHub(aad, data)
		if openErr != nil {
			http.Error(w, "MCP session expired; reconnect", 404)
			return
		}
		sessionID = string(plain)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, "https://api.githubcopilot.com/mcp/", http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	// No browser cookies, client-supplied authorization, routing parameters or
	// toolset overrides are forwarded to GitHub.
	for _, key := range []string{"Content-Type", "Accept", "Mcp-Protocol-Version", "Last-Event-Id"} {
		if value := r.Header.Get(key); value != "" {
			req.Header.Set(key, value)
		}
	}
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	req.Header.Set("Authorization", "Bearer "+string(token))
	req.Header.Set("User-Agent", "Mika")
	req.Header.Set("X-MCP-Toolsets", "repos,issues,pull_requests")
	resp, err := s.githubClient().Do(req)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "GitHub 工具暂时不可用"})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		writeJSON(w, 502, map[string]string{"error": "GitHub 工具返回了意外的重定向"})
		return
	}
	if value := resp.Header.Get("Mcp-Session-Id"); value != "" {
		if len(value) > 8192 {
			http.Error(w, "invalid upstream session", 502)
			return
		}
		if sessionID != "" && value == sessionID {
			w.Header().Set("Mcp-Session-Id", r.Header.Get("Mcp-Session-Id"))
		} else {
			wrapped, err := s.sealGitHub(aad, []byte(value))
			if err != nil {
				http.Error(w, "MCP session unavailable", 503)
				return
			}
			w.Header().Set("Mcp-Session-Id", base64.RawURLEncoding.EncodeToString(wrapped))
		}
	}
	for _, key := range []string{"Content-Type", "Mcp-Protocol-Version", "Retry-After", "Allow"} {
		if value := resp.Header.Get(key); value != "" {
			w.Header().Set(key, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	// Flush streamed MCP results without accumulating response bodies on host.
	buffer := make([]byte, 16384)
	for {
		n, readErr := resp.Body.Read(buffer)
		if n > 0 {
			if _, err := w.Write(buffer[:n]); err != nil {
				return
			}
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		}
		if readErr != nil {
			return
		}
	}
}
