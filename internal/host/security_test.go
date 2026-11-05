package host

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func securityServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	staticDir := filepath.Join(dir, "static")
	if err := writeIndex(staticDir); err != nil {
		t.Fatal(err)
	}
	s := &Server{
		cfg:   Config{Host: "127.0.0.1", Port: "8765", DataDir: dir, StaticDir: staticDir},
		store: openTestStore(t),
		rt:    &Runtime{err: context.Canceled},
		mail:  &captureMailer{},
	}
	return s, s.routes()
}

func securityAccount(t *testing.T, s *Server, email, password string) User {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.store.CreateUser(email, string(hash))
	if err != nil {
		t.Fatal(err)
	}
	// Most security tests exercise an already verified account. Migration and
	// unverified-session restrictions have their own integration tests.
	if _, err := s.store.db.Exec(`UPDATE users SET email_verified_at = ? WHERE id = ?`, now(), user.ID); err != nil {
		t.Fatal(err)
	}
	user.EmailVerifiedAt = now()
	return user
}

func securitySession(t *testing.T, s *Server, user User) *http.Cookie {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/login", nil)
	if err := s.startSession(rec, req, user.ID); err != nil {
		t.Fatal(err)
	}
	return cookieNamed(rec, sessionCookieName)
}

func TestLegacyIdentityCannotBeClaimedByRegistration(t *testing.T) {
	s, handler := securityServer(t)
	legacy, err := s.store.UpsertUser(User{ID: "legacy", Email: "Legacy@Example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.Insert(legacy.ID, "private legacy task"); err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateSession(legacy.ID, sessionKey(strings.Repeat("a", 64)), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	rec := postForm(handler, "/register", url.Values{"email": {"legacy@example.com"}, "password": {"attacker-password1"}, "confirm_password": {"attacker-password1"}})
	if rec.Code != http.StatusConflict || cookieNamed(rec, sessionCookieName) != nil {
		t.Fatalf("legacy claim: %d %s", rec.Code, rec.Body.String())
	}
	user, hash, err := s.store.UserByEmail("legacy@example.com")
	if err != nil || user.ID != legacy.ID || hash != "" {
		t.Fatalf("legacy identity changed: %#v, hash set=%v, err=%v", user, hash != "", err)
	}
	for _, password := range []string{"attacker-password", "mika-dummy-password", "password"} {
		rec = postForm(handler, "/login", url.Values{"email": {"legacy@example.com"}, "password": {password}})
		if rec.Code != http.StatusUnauthorized || cookieNamed(rec, sessionCookieName) != nil {
			t.Fatalf("passwordless login accepted: %d", rec.Code)
		}
	}
	if _, err := s.store.UserBySession(sessionKey(strings.Repeat("a", 64))); !errors.Is(err, ErrNotFound) {
		t.Fatalf("legacy session accepted: %v", err)
	}
	if cost, err := bcrypt.Cost([]byte(dummyPasswordHash)); err != nil || cost != bcrypt.DefaultCost {
		t.Fatalf("missing-account comparison needs a valid default-cost hash: %d %v", cost, err)
	}
}

func TestCredentialParsingRejectsAmbiguousAndOversizedInput(t *testing.T) {
	_, handler := securityServer(t)
	valid := "email=a%40example.com&password=valid-password"
	tests := []struct {
		name, path, contentType, body string
		status                        int
	}{
		{"query credentials", "/login?" + valid, "application/x-www-form-urlencoded", "", 400},
		{"body and query", "/login?password=leaked", "application/x-www-form-urlencoded", valid, 400},
		{"duplicate email", "/register", "application/x-www-form-urlencoded", valid + "&email=b%40example.com", 400},
		{"duplicate password", "/login", "application/x-www-form-urlencoded", valid + "&password=other", 400},
		{"bad encoding", "/login", "application/x-www-form-urlencoded", "email=%zz&password=x", 400},
		{"invalid email", "/register", "application/x-www-form-urlencoded", "email=a%40%40example.com&password=valid-password", 400},
		{"display name", "/register", "application/x-www-form-urlencoded", "email=Name%3Ca%40example.com%3E&password=valid-password", 400},
		{"bcrypt truncation", "/login", "application/x-www-form-urlencoded", "email=a%40example.com&password=" + strings.Repeat("x", 73), 400},
		{"invalid utf8", "/register", "application/x-www-form-urlencoded", "email=a%40example.com&password=%ff12345678", 400},
		{"oversized body", "/login", "application/x-www-form-urlencoded", valid + "&padding=" + strings.Repeat("x", maxCredentialBytes), 413},
		{"json", "/login", "application/json", `{"email":"a@example.com","password":"valid-password"}`, 415},
		{"multipart", "/register", "multipart/form-data; boundary=abc", valid, 415},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(test.body))
			req.Header.Set("Content-Type", test.contentType)
			rec := request(handler, req)
			if rec.Code != test.status || cookieNamed(rec, sessionCookieName) != nil {
				t.Fatalf("got %d; want %d: %s", rec.Code, test.status, rec.Body.String())
			}
		})
	}
}

func TestLoginRotatesSessionAndStoresOnlyHash(t *testing.T) {
	s, handler := securityServer(t)
	user := securityAccount(t, s, "a@example.com", "valid-password")
	old := securitySession(t, s, user)
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("email=a%40example.com&password=valid-password"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(old)
	rec := request(handler, req)
	current := cookieNamed(rec, sessionCookieName)
	if rec.Code != http.StatusSeeOther || current == nil || current.Value == old.Value || len(current.Value) != 64 {
		t.Fatalf("session not rotated: status=%d", rec.Code)
	}
	if !current.HttpOnly || !current.Secure || current.SameSite != http.SameSiteLaxMode || current.Expires.IsZero() {
		t.Fatalf("incomplete cookie protections: %#v", current)
	}
	if got := authed(handler, http.MethodGet, "/api/me", nil, old); got.Code != http.StatusUnauthorized {
		t.Fatalf("replaced token still works: %d", got.Code)
	}
	var storedHash string
	if err := s.store.db.QueryRow(`SELECT token_hash FROM sessions WHERE user_id = ?`, user.ID).Scan(&storedHash); err != nil || storedHash != sessionKey(current.Value) || storedHash == current.Value {
		t.Fatalf("session storage failed: %v", err)
	}
	logout := authed(handler, http.MethodPost, "/logout", nil, current)
	cleared := cookieNamed(logout, sessionCookieName)
	if logout.Code != http.StatusSeeOther || cleared == nil || cleared.MaxAge != -1 || !cleared.Expires.Before(time.Now()) {
		t.Fatalf("logout failed: %d", logout.Code)
	}
	if got := authed(handler, http.MethodGet, "/api/me", nil, current); got.Code != http.StatusUnauthorized {
		t.Fatalf("logged-out token still works: %d", got.Code)
	}
}

func TestSessionRotationRollsBackAndRejectsExpiredTokens(t *testing.T) {
	s, handler := securityServer(t)
	user := securityAccount(t, s, "a@example.com", "valid-password")
	old := securitySession(t, s, user)
	if err := s.store.replaceSession("nonexistent-user", sessionKey("replacement"), sessionKey(old.Value), time.Now().Add(time.Hour)); err == nil {
		t.Fatal("invalid session insert succeeded")
	}
	if _, err := s.store.UserBySession(sessionKey(old.Value)); err != nil {
		t.Fatalf("failed rotation revoked the current session: %v", err)
	}
	if _, err := s.store.db.Exec(`UPDATE sessions SET expires_at = ? WHERE token_hash = ?`, time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano), sessionKey(old.Value)); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{old.Value, strings.Repeat("z", 64), "short", strings.Repeat("f", 64)} {
		if got := authed(handler, http.MethodGet, "/api/me", nil, &http.Cookie{Name: sessionCookieName, Value: value}); got.Code != http.StatusUnauthorized {
			t.Fatalf("invalid/expired token accepted: %d", got.Code)
		}
	}
}

func TestAuthFailsClosedOnDatabaseFailure(t *testing.T) {
	s, handler := securityServer(t)
	user := securityAccount(t, s, "a@example.com", "valid-password")
	cookie := securitySession(t, s, user)
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/me", "/logout"} {
		method := http.MethodGet
		if path == "/logout" {
			method = http.MethodPost
		}
		rec := authed(handler, method, path, nil, cookie)
		if rec.Code != http.StatusServiceUnavailable || cookieNamed(rec, sessionCookieName) != nil {
			t.Fatalf("database failure was hidden for %s: %d", path, rec.Code)
		}
	}
}

func TestAllMutationRoutesRejectCrossOrigin(t *testing.T) {
	s, handler := securityServer(t)
	user := securityAccount(t, s, "a@example.com", "valid-password")
	cookie := securitySession(t, s, user)
	task, err := s.store.Insert(user.ID, "private")
	if err != nil {
		t.Fatal(err)
	}
	paths := []struct{ method, path string }{
		{"POST", "/api/me/password-reminder/dismiss"},
		{"POST", "/api/me/password"},
		{"PATCH", "/api/me"},
		{"POST", "/login"}, {"POST", "/register"}, {"POST", "/logout"}, {"POST", "/api/tasks"},
		{"PATCH", "/api/tasks/" + task.ID}, {"DELETE", "/api/tasks/" + task.ID},
	}
	for _, suffix := range []string{"messages", "cancel", "title", "files", "resume"} {
		paths = append(paths, struct{ method, path string }{"POST", "/api/tasks/" + task.ID + "/" + suffix})
	}
	headers := []map[string]string{
		{"Origin": "https://evil.example"},
		{"Origin": "https://127.0.0.1:8765"},
		{"Origin": "null"},
		{"Origin": "http://user@127.0.0.1:8765"},
		{"Origin": "http://127.0.0.1:8765/path"},
		{"Sec-Fetch-Site": "cross-site"},
		{"Sec-Fetch-Site": "same-site"},
	}
	for _, route := range paths {
		for _, values := range headers {
			req := httptest.NewRequest(route.method, route.path, strings.NewReader(`{}`))
			req.AddCookie(cookie)
			for name, value := range values {
				req.Header.Set(name, value)
			}
			rec := request(handler, req)
			if rec.Code != http.StatusForbidden || cookieNamed(rec, sessionCookieName) != nil {
				t.Fatalf("cross-origin %s %s (%v) got %d", route.method, route.path, values, rec.Code)
			}
		}
	}
	if _, err := s.store.Get(task.ID); err != nil {
		t.Fatalf("blocked request changed the task: %v", err)
	}
	if got := authed(handler, http.MethodGet, "/api/me", nil, cookie); got.Code != http.StatusOK {
		t.Fatalf("blocked logout revoked the session: %d", got.Code)
	}
}

func TestEveryTaskRouteEnforcesOwnership(t *testing.T) {
	s, handler := securityServer(t)
	owner := securityAccount(t, s, "owner@example.com", "valid-password")
	other := securityAccount(t, s, "other@example.com", "valid-password")
	cookie := securitySession(t, s, other)
	task, err := s.store.Insert(owner.ID, "private")
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct{ method, suffix string }{
		{"GET", ""}, {"DELETE", ""}, {"PATCH", ""}, {"GET", "/events"}, {"GET", "/files"},
		{"GET", "/file?path=secret.txt"}, {"POST", "/messages"}, {"POST", "/cancel"},
		{"GET", "/file?path=secret.txt&download=1"},
		{"POST", "/title"}, {"POST", "/files"}, {"POST", "/resume"},
	} {
		path := "/api/tasks/" + task.ID + route.suffix
		rec := authed(handler, route.method, path, strings.NewReader(`{}`), cookie)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("foreign task %s %s: %d", route.method, path, rec.Code)
		}
	}
}

func TestHostValidationAndPublicOriginCookies(t *testing.T) {
	s, handler := securityServer(t)
	for _, host := range []string{"evil.example:8765", "127.0.0.1:9999", "127.0.0.1.evil.example:8765"} {
		req := httptest.NewRequest(http.MethodGet, "/login", nil)
		req.Host = host
		if got := request(handler, req); got.Code != http.StatusForbidden {
			t.Fatalf("untrusted Host %q accepted: %d", host, got.Code)
		}
	}
	for _, host := range []string{"127.0.0.1:8765", "localhost:8765", "[::1]:8765"} {
		req := httptest.NewRequest(http.MethodGet, "/login", nil)
		req.Host = host
		if got := request(handler, req); got.Code != http.StatusOK {
			t.Fatalf("local Host %q rejected: %d", host, got.Code)
		}
	}
	s.cfg.Host = "0.0.0.0"
	s.cfg.PublicOrigin = "https://mika.example"
	req := httptest.NewRequest(http.MethodPost, "http://mika.example/register", strings.NewReader("email=a%40example.com&password=valid-password1&confirm_password=valid-password1"))
	req.Header.Set("Origin", "https://mika.example")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := request(handler, req)
	cookie := cookieNamed(rec, emailChallengeCookie)
	if rec.Code != http.StatusSeeOther || cookie == nil || !cookie.Secure {
		t.Fatalf("public HTTPS verification cookie: %d %#v", rec.Code, cookie)
	}
	spoof := httptest.NewRequest(http.MethodGet, "http://evil.example/login", nil)
	spoof.Header.Set("X-Forwarded-Host", "mika.example")
	spoof.Header.Set("X-Forwarded-Proto", "https")
	if got := request(handler, spoof); got.Code != http.StatusForbidden {
		t.Fatalf("forwarded headers bypassed Host check: %d", got.Code)
	}
	s.cfg.PublicOrigin = ""
	req.TLS = &tls.ConnectionState{}
	if !s.authCookie(req, sessionCookieName, "value", time.Hour).Secure {
		t.Fatal("TLS cookie is not Secure")
	}
}

func TestSensitiveResponsesCannotBeCachedOrFramed(t *testing.T) {
	s, handler := securityServer(t)
	user := securityAccount(t, s, "a@example.com", "valid-password")
	cookie := securitySession(t, s, user)
	for _, path := range []string{"/", "/login", "/register", "/api/me", "/api/tasks"} {
		rec := authed(handler, http.MethodGet, path, nil, cookie)
		if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatalf("missing response protections for %s: %v", path, rec.Header())
		}
	}
}

func TestBrowserCSPAllowsHTTPSFaviconsOnlyAsImages(t *testing.T) {
	for _, source := range []string{"'self'", "https://mika.example:8443"} {
		directives := make(map[string]string)
		for _, directive := range strings.Split(browserCSP(source), ";") {
			fields := strings.Fields(directive)
			if len(fields) > 1 {
				directives[fields[0]] = strings.Join(fields[1:], " ")
			}
		}
		if directives["img-src"] != source+" data: blob: https:" {
			t.Fatalf("HTTPS source icons must be allowed as images: %v", directives)
		}
		for _, name := range []string{"default-src", "script-src", "connect-src", "form-action"} {
			if directives[name] != source {
				t.Fatalf("source icons widened %s: %v", name, directives)
			}
		}
	}
}

func TestAuthLimitsAccountIPConcurrencyAndRecovery(t *testing.T) {
	now := time.Now()
	var limiter authLimiter
	for i := 0; i < authAccountAttempts; i++ {
		release, retry := limiter.acquire(fmt.Sprintf("192.0.2.%d", i), " A@Example.COM ", now)
		if retry != 0 {
			t.Fatalf("account blocked early: %v", retry)
		}
		release()
	}
	if _, retry := limiter.acquire("203.0.113.1", "a@example.com", now); retry != 15*time.Minute {
		t.Fatalf("account limit bypassed with new IP/casing: %v", retry)
	}
	if release, retry := limiter.acquire("203.0.113.1", "a@example.com", now.Add(15*time.Minute)); retry != 0 {
		t.Fatalf("limit did not expire: %v", retry)
	} else {
		release()
	}

	limiter = authLimiter{}
	for i := 0; i < authIPAttempts; i++ {
		release, retry := limiter.acquire("192.0.2.1", fmt.Sprintf("user%d@example.com", i), now)
		if retry != 0 {
			t.Fatalf("IP blocked early: %v", retry)
		}
		release()
	}
	if _, retry := limiter.acquire("192.0.2.1", "new@example.com", now); retry != time.Minute {
		t.Fatalf("IP limit bypassed with new account: %v", retry)
	}

	limiter = authLimiter{}
	var releases []func()
	for i := 0; i < authConcurrent; i++ {
		release, retry := limiter.acquire(fmt.Sprint(i), fmt.Sprint(i), now)
		if retry != 0 {
			t.Fatal(retry)
		}
		releases = append(releases, release)
	}
	if _, retry := limiter.acquire("new", "new", now); retry != time.Second {
		t.Fatalf("concurrency limit missing: %v", retry)
	}
	for _, release := range releases {
		release()
		release()
	}
	if limiter.active != 0 {
		t.Fatalf("permit leaked: %d", limiter.active)
	}

	limiter = authLimiter{windows: make(map[string]authWindow)}
	for i := 0; i < authLimitEntries; i++ {
		limiter.windows[fmt.Sprint(i)] = authWindow{count: 1, expires: now.Add(time.Minute)}
	}
	if _, retry := limiter.acquire("new", "new", now); retry <= 0 || len(limiter.windows) != authLimitEntries {
		t.Fatal("key flooding evicted live limits or grew the map")
	}
}

func TestAuthLimiterIsAtomic(t *testing.T) {
	var limiter authLimiter
	var allowed atomic.Int32
	var wg sync.WaitGroup
	now := time.Now()
	for i := 0; i < 100; i++ {
		wg.Go(func() {
			release, retry := limiter.acquire("192.0.2.1", "a@example.com", now)
			if retry == 0 {
				allowed.Add(1)
				release()
			}
		})
	}
	wg.Wait()
	if allowed.Load() > authAccountAttempts || limiter.active != 0 {
		t.Fatalf("concurrent attempts bypassed limit: %d active=%d", allowed.Load(), limiter.active)
	}
}

func TestHTTPAuthThrottlingIgnoresForwardedIP(t *testing.T) {
	s, handler := securityServer(t)
	now := time.Now()
	for i := 0; i < authIPAttempts; i++ {
		release, retry := s.authLimits.acquire("192.0.2.1", fmt.Sprintf("user%d@example.com", i), now)
		if retry != 0 {
			t.Fatal(retry)
		}
		release()
	}
	for _, path := range []string{"/login", "/register"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("email=new%40example.com&password=valid-password1&confirm_password=valid-password1"))
		req.RemoteAddr = "192.0.2.1:12345"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", "203.0.113.1")
		req.Header.Set("X-Real-IP", "203.0.113.2")
		rec := request(handler, req)
		if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || cookieNamed(rec, sessionCookieName) != nil {
			t.Fatalf("throttle %s: %d %v", path, rec.Code, rec.Header())
		}
	}
}

func TestHostForwardsTaskAuthentication(t *testing.T) {
	var seen atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer task-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		seen.Add(1)
		_, _ = w.Write([]byte(`{"busy":true,"stopped":true}`))
	}))
	t.Cleanup(upstream.Close)
	s := &Server{quick: upstream.Client(), stream: upstream.Client()}
	task := Task{HostPort: testPort(t, upstream), Token: "task-secret"}
	if code, err := s.forwardMessage(t.Context(), task, "hello"); err != nil || code != http.StatusOK {
		t.Fatalf("message: %d %v", code, err)
	}
	if code, stopped, err := s.forwardCancel(t.Context(), task); err != nil || code != http.StatusOK || !stopped {
		t.Fatalf("cancel: %d %v", code, err)
	}
	if busy, err := s.agentBusy(t.Context(), task); err != nil || !busy {
		t.Fatalf("health: %v %v", busy, err)
	}
	if err := s.proxyEvents(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/events", nil), task, "0&unexpected=value"); err != nil {
		t.Fatal(err)
	}
	if err := waitHealthy(t.Context(), task.HostPort, task.Token); err != nil {
		t.Fatal(err)
	}
	if seen.Load() != 5 {
		t.Fatalf("missing authenticated upstream calls: %d", seen.Load())
	}
	task.Token = "wrong-task"
	if _, err := s.agentBusy(t.Context(), task); err == nil {
		t.Fatal("unauthorized health response accepted")
	}
}

func TestStoppedTaskTokenCannotUseModelProxy(t *testing.T) {
	s, _ := securityServer(t)
	user := securityAccount(t, s, "a@example.com", "valid-password")
	task, err := s.store.Insert(user.ID, "private")
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"stopped", "error"} {
		if err := s.store.SetStatus(task.ID, status); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/llm/v1/chat/completions", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+task.Token)
		rec := httptest.NewRecorder()
		s.proxyChat(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("inactive task authorized: %s %d", status, rec.Code)
		}
	}
}

func TestStreamStopsWhenSessionIsRevoked(t *testing.T) {
	s, _ := securityServer(t)
	user := securityAccount(t, s, "stream@example.com", "valid-password")
	cookie := securitySession(t, s, user)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(ctx)
	req.AddCookie(cookie)
	checks := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.monitorStreamSession(req, checks, cancel)
	}()
	if err := s.store.DeleteSession(sessionKey(cookie.Value)); err != nil {
		t.Fatal(err)
	}
	checks <- time.Now()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("revoked session kept its stream open")
	}
	<-done
}

func TestRemotePlaintextConsoleIsRejected(t *testing.T) {
	s, handler := securityServer(t)
	s.cfg.Host = "0.0.0.0"
	for _, path := range []string{"/login", "/register", "/api/me"} {
		req := httptest.NewRequest(http.MethodGet, "http://192.0.2.1:8765"+path, nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		rec := request(handler, req)
		if rec.Code != http.StatusUpgradeRequired || cookieNamed(rec, sessionCookieName) != nil {
			t.Fatalf("remote HTTP %s: %d", path, rec.Code)
		}
	}
}

func TestOriginConfigurationRejectsMalformedValues(t *testing.T) {
	for _, raw := range []string{
		"", "null", "ftp://mika.example", "https://user@mika.example", "https://mika.example/",
		"https://mika.example?x=1", "https://mika.example#", "https://mika.example:", "https://mika.example:65536",
	} {
		if _, err := parseOrigin(raw); err == nil {
			t.Errorf("invalid origin accepted: %q", raw)
		}
	}
	for _, raw := range []string{"http://localhost:8765", "https://mika.example", "http://[::1]:8765"} {
		if _, err := parseOrigin(raw); err != nil {
			t.Errorf("valid origin rejected: %q %v", raw, err)
		}
	}
}

func TestCanceledStreamDoesNotReplayPrivateHistory(t *testing.T) {
	s, _ := securityServer(t)
	stateDir := filepath.Join(s.workspace("abcd1234"), ".mika")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "events.jsonl"), []byte("{\"seq\":1,\"type\":\"assistant\",\"text\":\"private history\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	s.replayEvents(rec, req, "abcd1234", "0")
	if rec.Body.Len() != 0 {
		t.Fatalf("canceled stream replayed history: %s", rec.Body.String())
	}
}
