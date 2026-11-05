package host

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"mika/internal/mcpclient"
)

type githubTransport func(*http.Request) (*http.Response, error)

func (f githubTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func githubReply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func githubBegin(t *testing.T, s *Server, handler http.Handler, cookie *http.Cookie) *url.URL {
	t.Helper()
	s.cfg.GitHubClientID, s.cfg.GitHubClientSecret = "fixture-client", "fixture-secret"
	rec := authed(handler, "POST", "/api/me/github/oauth", nil, cookie)
	if rec.Code != 200 {
		t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
	}
	var result map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(result["url"])
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "github.com" || u.Query().Get("scope") != "repo" || strings.Contains(result["url"], "fixture-secret") {
		t.Fatal("invalid authorize URL")
	}
	return u
}

func TestGitHubOAuthAccountIsolationAndState(t *testing.T) {
	s, handler := securityServer(t)
	owner := securityAccount(t, s, "github-a@example.com", "valid-password")
	other := securityAccount(t, s, "github-b@example.com", "valid-password")
	cookie, otherCookie := securitySession(t, s, owner), securitySession(t, s, other)
	if rec := authed(handler, "POST", "/api/me/github/oauth", nil, nil); rec.Code != 401 {
		t.Fatal("unauthenticated OAuth start accepted")
	}
	if rec := authed(handler, "POST", "/api/me/github/oauth", nil, cookie); rec.Code != 503 {
		t.Fatal("missing app accepted")
	}
	if rec := authed(handler, "DELETE", "/api/me/github", nil, nil); rec.Code != 401 {
		t.Fatal("unauthenticated unlink accepted")
	}
	start := githubBegin(t, s, handler, cookie)
	challenge := start.Query().Get("code_challenge")
	var exchanges atomic.Int32
	s.githubHTTP = &http.Client{Transport: githubTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://github.com/login/oauth/access_token":
			exchanges.Add(1)
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			proof := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("client_secret") != "fixture-secret" || r.Form.Get("code") != "fixture-code" || base64.RawURLEncoding.EncodeToString(proof[:]) != challenge {
				t.Error("OAuth exchange/PKCE incorrect")
			}
			return githubReply(200, `{"access_token":"owner-github-secret"}`), nil
		case "https://api.github.com/user":
			if r.Header.Get("Authorization") != "Bearer owner-github-secret" {
				t.Error("identity auth missing")
			}
			return githubReply(200, `{"login":"alice-gh","id":1001}`), nil
		default:
			t.Errorf("unexpected URL %s", r.URL)
			return githubReply(500, `{}`), nil
		}
	})}
	callback := "/auth/github/callback?state=" + start.Query().Get("state") + "&code=fixture-code"
	if rec := authed(handler, "GET", callback, nil, otherCookie); rec.Code != 400 {
		t.Fatal("another account consumed state")
	}
	if exchanges.Load() != 0 {
		t.Fatal("invalid state reached GitHub")
	}
	rec := authed(handler, "GET", callback, nil, cookie)
	if rec.Code != 303 || rec.Header().Get("Location") != "/?github=connected" {
		t.Fatalf("callback: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("callback could leak authorization URL")
	}
	if rec := authed(handler, "GET", callback, nil, cookie); rec.Code != 400 {
		t.Fatal("state replay accepted")
	}
	connection, err := s.githubConnection(owner.ID)
	if err != nil || connection.Login != "alice-gh" || strings.Contains(string(connection.Token), "owner-github-secret") {
		t.Fatal("credential not encrypted")
	}
	plain, err := s.openGitHub("token:"+owner.ID, connection.Token)
	if err != nil || string(plain) != "owner-github-secret" {
		t.Fatal("credential cannot decrypt")
	}
	if _, err := s.openGitHub("token:"+other.ID, connection.Token); err == nil {
		t.Fatal("ciphertext was transferable to another account")
	}
	// The persisted host key survives a control-plane restart.
	fresh := &Server{cfg: s.cfg, store: s.store}
	if plain, err := fresh.openGitHub("token:"+owner.ID, connection.Token); err != nil || string(plain) != "owner-github-secret" {
		t.Fatal("persisted key failed")
	}
	for _, item := range []struct {
		cookie    *http.Cookie
		connected bool
	}{{cookie, true}, {otherCookie, false}} {
		rec := authed(handler, "GET", "/api/me/github", nil, item.cookie)
		var result struct {
			Connected bool `json:"connected"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.Connected != item.connected || strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), `"token"`) {
			t.Fatalf("status isolation/leak: %s", rec.Body.String())
		}
	}
	// Cancellation preserves an existing connection and consumes its state.
	start = githubBegin(t, s, handler, cookie)
	rec = authed(handler, "GET", "/auth/github/callback?state="+start.Query().Get("state")+"&error=access_denied", nil, cookie)
	if rec.Code != 303 || rec.Header().Get("Location") != "/?github=denied" {
		t.Fatal("denied flow failed")
	}
	if connected, _ := s.hasGitHub(owner.ID); !connected {
		t.Fatal("denied flow removed existing connection")
	}
	// Disconnect cancels pending authorizations as well as current credentials.
	start = githubBegin(t, s, handler, cookie)
	if rec := authed(handler, "DELETE", "/api/me/github", nil, cookie); rec.Code != 200 {
		t.Fatal("unlink failed")
	}
	if rec := authed(handler, "GET", "/auth/github/callback?state="+start.Query().Get("state")+"&code=fixture-code", nil, cookie); rec.Code != 400 {
		t.Fatal("unlinked flow reconnected")
	}
	if connected, _ := s.hasGitHub(owner.ID); connected {
		t.Fatal("unlink kept connection")
	}
}

func TestGitHubOAuthExpirySessionBindingAndFailures(t *testing.T) {
	s, handler := securityServer(t)
	user := securityAccount(t, s, "gh-state@example.com", "valid-password")
	cookie := securitySession(t, s, user)
	start := githubBegin(t, s, handler, cookie)
	if _, err := s.store.db.Exec(`UPDATE github_oauth_states SET expires_at=0`); err != nil {
		t.Fatal(err)
	}
	callback := func(u *url.URL) string {
		return "/auth/github/callback?state=" + u.Query().Get("state") + "&code=fixture-code"
	}
	if rec := authed(handler, "GET", callback(start), nil, cookie); rec.Code != 400 {
		t.Fatal("expired state accepted")
	}
	start = githubBegin(t, s, handler, cookie)
	newCookie := securitySession(t, s, user)
	if rec := authed(handler, "GET", callback(start), nil, newCookie); rec.Code != 400 {
		t.Fatal("another browser session consumed state")
	}
	start = githubBegin(t, s, handler, newCookie)
	s.githubHTTP = &http.Client{Transport: githubTransport(func(r *http.Request) (*http.Response, error) {
		return githubReply(200, `{"error":"bad_verification_code","error_description":"fixture-secret should not escape"}`), nil
	})}
	rec := authed(handler, "GET", callback(start), nil, newCookie)
	if rec.Code != 303 || rec.Header().Get("Location") != "/?github=failed" || strings.Contains(rec.Body.String(), "fixture-secret") {
		t.Fatal("OAuth failure leaked provider output")
	}
	if found, _ := s.hasGitHub(user.ID); found {
		t.Fatal("failed OAuth stored credentials")
	}
	// Disconnect while GitHub is responding must also prevent the late save.
	start = githubBegin(t, s, handler, newCookie)
	s.githubHTTP = &http.Client{Transport: githubTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "github.com" {
			return githubReply(200, `{"access_token":"late-secret"}`), nil
		}
		if err := s.removeGitHub(user.ID); err != nil {
			t.Error(err)
		}
		return githubReply(200, `{"login":"late","id":9}`), nil
	})}
	rec = authed(handler, "GET", callback(start), nil, newCookie)
	if rec.Header().Get("Location") != "/?github=failed" {
		t.Fatal("late callback resurrected connection")
	}
}

func TestGitHubProxyUsesTaskOwnerAndRevokesSessions(t *testing.T) {
	s, handler := securityServer(t)
	owner := securityAccount(t, s, "gh-proxy-a@example.com", "valid-password")
	other := securityAccount(t, s, "gh-proxy-b@example.com", "valid-password")
	cookie, otherCookie := securitySession(t, s, owner), securitySession(t, s, other)
	for _, item := range []struct {
		user   User
		cookie *http.Cookie
		token  string
	}{{owner, cookie, "alice-token"}, {other, otherCookie, "bob-token"}} {
		if err := s.saveGitHub(item.user.ID, sessionKey(item.cookie.Value), "", item.token, "oauth", githubConnection{Login: item.token, ID: 1}); err != nil {
			t.Fatal(err)
		}
	}
	makeTask := func(user User) Task {
		task, err := s.store.Insert(user.ID, "github")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.store.SetStatus(task.ID, "running"); err != nil {
			t.Fatal(err)
		}
		return task
	}
	a, b := makeTask(owner), makeTask(other)
	var lastToken string
	var calls int
	s.githubHTTP = &http.Client{Transport: githubTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		lastToken = r.Header.Get("Authorization")
		if r.URL.String() != "https://api.githubcopilot.com/mcp/" || r.Header.Get("Cookie") != "" || r.Header.Get("X-MCP-Toolsets") != "repos,issues,pull_requests" {
			t.Error("untrusted upstream routing/header")
		}
		if value := r.Header.Get("Mcp-Session-Id"); value != "" && value != "upstream-session" {
			t.Error("wrapped session not unwrapped")
		}
		response := githubReply(200, `{"jsonrpc":"2.0","id":1,"result":{}}`)
		response.Header.Set("Mcp-Session-Id", "upstream-session")
		return response, nil
	})}
	call := func(token, session string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/github/mcp?user_id="+other.ID, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Cookie", "private-cookie")
		req.Header.Set("X-MCP-Toolsets", "all")
		if session != "" {
			req.Header.Set("Mcp-Session-Id", session)
		}
		rec := httptest.NewRecorder()
		s.proxyGitHub(rec, req)
		return rec
	}
	if rec := call("wrong", ""); rec.Code != 401 || calls != 0 {
		t.Fatal("invalid task authorized")
	}
	rec := call(a.Token, "")
	if rec.Code != 200 || lastToken != "Bearer alice-token" {
		t.Fatal("owner routing failed")
	}
	session := rec.Header().Get("Mcp-Session-Id")
	if session == "" || session == "upstream-session" {
		t.Fatal("upstream session not protected")
	}
	if rec := call(b.Token, session); rec.Code != 404 {
		t.Fatal("another task replayed owner's MCP session")
	}
	if rec := call(a.Token, session); rec.Code != 200 {
		t.Fatal("own session rejected")
	}
	if rec := call(b.Token, ""); rec.Code != 200 || lastToken != "Bearer bob-token" {
		t.Fatal("other user routing failed")
	}
	if rec := authed(handler, "DELETE", "/api/me/github", nil, cookie); rec.Code != 200 {
		t.Fatal("disconnect failed")
	}
	if rec := call(a.Token, session); rec.Code != 403 {
		t.Fatal("disconnected task retained GitHub access")
	}
	if rec := call(b.Token, ""); rec.Code != 200 || lastToken != "Bearer bob-token" {
		t.Fatal("disconnect affected another user")
	}
	if err := s.saveGitHub(owner.ID, sessionKey(cookie.Value), "", "new-owner-token", "oauth", githubConnection{Login: "new-owner", ID: 2}); err != nil {
		t.Fatal(err)
	}
	if rec := call(a.Token, session); rec.Code != 404 {
		t.Fatal("reconnected identity accepted old MCP session")
	}
	if rec := call(a.Token, ""); rec.Code != 200 || lastToken != "Bearer new-owner-token" {
		t.Fatal("new credentials not applied immediately")
	}
	if err := s.store.SetStatus(a.ID, "stopped"); err != nil {
		t.Fatal(err)
	}
	if rec := call(a.Token, ""); rec.Code != 401 {
		t.Fatal("stopped task authorized")
	}
}

func TestGitHubTaskConfigRemovesSharedCredentials(t *testing.T) {
	raw := `{"mcpServers":{"github":{"url":"https://other.example/mcp","headers":{"Authorization":"Bearer old-secret"}},"shared-alias":{"url":"https://api.githubcopilot.com/mcp/","headers":{"Authorization":"Bearer old-secret"}},"other":{"url":"https://other.example/mcp"}}}`
	for _, enabled := range []bool{true, false} {
		data, err := taskMCPConfig(raw, StartSpec{GitHubEnabled: enabled, Token: "task-token", LLMBase: "http://host.docker.internal:8766/llm/v1"})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(data, "old-secret") || strings.Contains(data, "shared-alias") {
			t.Fatal("shared GitHub identity retained")
		}
		cfg, err := mcpclient.Parse([]byte(data))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := cfg.Servers["other"]; !ok {
			t.Fatal("unrelated MCP removed")
		}
		server, ok := cfg.Servers["github"]
		if ok != enabled {
			t.Fatal("GitHub availability differs from task owner")
		}
		if enabled && (server.URL != "http://host.docker.internal:8766/github/mcp" || server.Headers["Authorization"] != "Bearer task-token") {
			t.Fatal("per-task GitHub proxy missing")
		}
	}
}

func TestGitHubMCPDiscoveryAndCallThroughHost(t *testing.T) {
	s, _ := securityServer(t)
	user := securityAccount(t, s, "gh-mcp@example.com", "valid-password")
	cookie := securitySession(t, s, user)
	if err := s.saveGitHub(user.ID, sessionKey(cookie.Value), "", "mcp-owner-secret", "oauth", githubConnection{Login: "mcp-owner", ID: 4}); err != nil {
		t.Fatal(err)
	}
	task, err := s.store.Insert(user.ID, "MCP")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetStatus(task.ID, "running"); err != nil {
		t.Fatal(err)
	}
	s.githubHTTP = &http.Client{Transport: githubTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer mcp-owner-secret" {
			t.Error("wrong GitHub token")
		}
		if r.Method == "GET" {
			return githubReply(405, `{}`), nil
		}
		if r.Method == "DELETE" {
			return githubReply(200, `{}`), nil
		}
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if len(request.ID) == 0 {
			return githubReply(202, ``), nil
		}
		var result string
		switch request.Method {
		case "server/discover":
			return githubReply(200, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}`, request.ID)), nil
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"github-fixture","version":"1"}}`
		case "tools/list":
			result = `{"tools":[{"name":"get_file_contents","description":"Read file","inputSchema":{"type":"object","properties":{}}}]}`
		case "tools/call":
			result = `{"content":[{"type":"text","text":"README from owner's repository"}]}`
		default:
			t.Errorf("unexpected RPC %s", request.Method)
		}
		resp := githubReply(200, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, request.ID, result))
		resp.Header.Set("Mcp-Session-Id", "github-session")
		return resp, nil
	})}
	proxy := httptest.NewServer(http.HandlerFunc(s.proxyGitHub))
	defer proxy.Close()
	client := mcpclient.Open(t.Context(), mcpclient.Config{Servers: map[string]mcpclient.ServerConfig{"github": {Type: "http", URL: proxy.URL, Headers: map[string]string{"Authorization": "Bearer " + task.Token}}}}, t.TempDir(), func(name, message string) { t.Log(name, message) })
	defer client.Close()
	if len(client.Schemas) != 1 {
		t.Fatalf("GitHub tools not discovered: %d", len(client.Schemas))
	}
	name := client.Schemas[0]["function"].(map[string]any)["name"].(string)
	output, ok := client.Call(t.Context(), name, `{}`)
	if !ok || !strings.Contains(output, "README from owner's repository") {
		t.Fatalf("MCP call failed: %s", output)
	}
}
