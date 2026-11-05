package host

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (s *Server) githubClient() *http.Client {
	// A custom transport allows wire-level tests without configurable credential
	// destinations. All production URLs are fixed GitHub HTTPS endpoints.
	client := &http.Client{Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if s.githubHTTP != nil {
		client.Transport = s.githubHTTP.Transport
	}
	return client
}

func githubSessionHash(r *http.Request) string {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return ""
	}
	return sessionKey(cookie.Value)
}

func (s *Server) gitHubStatus(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	connection, err := s.githubConnection(user.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		writeJSON(w, 500, map[string]string{"error": "GitHub 连接状态暂时不可用"})
		return
	}
	writeJSON(w, 200, map[string]any{"connected": err == nil, "account": connection, "oauth_available": s.cfg.GitHubClientID != "" && s.cfg.GitHubClientSecret != ""})
}

func (s *Server) githubIdentity(r *http.Request, token string) (githubConnection, error) {
	req, err := http.NewRequestWithContext(r.Context(), "GET", "https://api.github.com/user", nil)
	if err != nil {
		return githubConnection{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Mika")
	resp, err := s.githubClient().Do(req)
	if err != nil {
		return githubConnection{}, errors.New("GitHub 暂时无法连接，请稍后重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return githubConnection{}, errors.New("GitHub 授权无效或已过期，请检查后重试")
	}
	var identity githubConnection
	if err := json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&identity); err != nil || identity.ID <= 0 || identity.Login == "" {
		return githubConnection{}, errors.New("GitHub 账号信息无法读取")
	}
	return identity, nil
}

func (s *Server) disconnectGitHub(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	if err := s.removeGitHub(user.ID); err != nil {
		writeJSON(w, 500, map[string]string{"error": "GitHub 连接暂时无法断开"})
		return
	}
	s.gitHubStatus(w, r)
}

func (s *Server) githubCallbackURL(r *http.Request) string {
	origin := s.cfg.PublicOrigin
	if origin == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		origin = scheme + "://" + r.Host
	}
	return origin + "/auth/github/callback"
}

func (s *Server) startGitHubOAuth(w http.ResponseWriter, r *http.Request) {
	if s.cfg.GitHubClientID == "" || s.cfg.GitHubClientSecret == "" {
		writeJSON(w, 503, map[string]string{"error": "管理员尚未开放 GitHub 授权，请稍后再试"})
		return
	}
	user, _ := currentUser(r)
	state, err := randomHex(32)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法开始 GitHub 授权"})
		return
	}
	verifier, err := randomHex(32)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法开始 GitHub 授权"})
		return
	}
	// Keep only the latest flow per account and expire abandoned flows.
	tx, err := s.store.db.Begin()
	if err == nil {
		defer tx.Rollback()
		_, err = tx.Exec(`DELETE FROM github_oauth_states WHERE user_id = ? OR expires_at <= ?`, user.ID, time.Now().Unix())
		if err == nil {
			_, err = tx.Exec(`INSERT INTO github_oauth_states (state_hash,user_id,session_hash,verifier,expires_at) VALUES (?,?,?,?,?)`, sessionKey(state), user.ID, githubSessionHash(r), verifier, time.Now().Add(10*time.Minute).Unix())
		}
		if err == nil {
			err = tx.Commit()
		}
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法开始 GitHub 授权"})
		return
	}
	challenge := sha256.Sum256([]byte(verifier))
	query := url.Values{"client_id": {s.cfg.GitHubClientID}, "redirect_uri": {s.githubCallbackURL(r)}, "scope": {"repo"}, "state": {state}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}}
	writeJSON(w, 200, map[string]string{"url": "https://github.com/login/oauth/authorize?" + query.Encode()})
}

func (s *Server) gitHubOAuthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	user, _ := currentUser(r)
	state := r.URL.Query().Get("state")
	if len(state) != 64 {
		http.Error(w, "GitHub 授权已失效，请重新连接", 400)
		return
	}
	verifier, err := s.githubVerifier(state, user.ID, githubSessionHash(r))
	if err != nil {
		http.Error(w, "GitHub 授权已失效，请重新连接", 400)
		return
	}
	finish := func(outcome string) {
		_, _ = s.store.db.Exec(`DELETE FROM github_oauth_states WHERE state_hash = ? AND user_id = ?`, sessionKey(state), user.ID)
		http.Redirect(w, r, "/?github="+outcome, http.StatusSeeOther)
	}
	if r.URL.Query().Get("error") != "" {
		finish("denied")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" || len(code) > 4096 || s.cfg.GitHubClientID == "" || s.cfg.GitHubClientSecret == "" {
		finish("failed")
		return
	}
	values := url.Values{"client_id": {s.cfg.GitHubClientID}, "client_secret": {s.cfg.GitHubClientSecret}, "code": {code}, "redirect_uri": {s.githubCallbackURL(r)}, "code_verifier": {verifier}}
	req, err := http.NewRequestWithContext(r.Context(), "POST", "https://github.com/login/oauth/access_token", strings.NewReader(values.Encode()))
	if err != nil {
		finish("failed")
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.githubClient().Do(req)
	if err != nil {
		finish("failed")
		return
	}
	defer resp.Body.Close()
	var granted struct {
		Token string `json:"access_token"`
		Error string `json:"error"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&granted) != nil || granted.Token == "" || granted.Error != "" {
		finish("failed")
		return
	}
	identity, err := s.githubIdentity(r, granted.Token)
	if err != nil {
		finish("failed")
		return
	}
	if err := s.saveGitHub(user.ID, githubSessionHash(r), sessionKey(state), granted.Token, "oauth", identity); err != nil {
		finish("failed")
		return
	}
	finish("connected")
}
