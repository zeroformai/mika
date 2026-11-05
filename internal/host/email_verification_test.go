package host

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"mika/internal/mailer"

	"golang.org/x/crypto/bcrypt"
)

type capturedMail struct{ to, subject, body, html string }
type captureMailer struct {
	mu       sync.Mutex
	messages []capturedMail
	err      error
}

func (m *captureMailer) SendHTML(_ context.Context, to, subject, body, html string, _ ...mailer.InlineImage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messages = append(m.messages, capturedMail{to, subject, body, html})
	return m.err
}
func (m *captureMailer) code(t *testing.T) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.messages) == 0 {
		t.Fatal("no verification email sent")
	}
	match := regexp.MustCompile(`验证码是：(\d{6})`).FindStringSubmatch(m.messages[len(m.messages)-1].body)
	if len(match) != 2 {
		t.Fatal("email does not contain a six-digit code")
	}
	return match[1]
}

func emailForm(handler http.Handler, path string, values url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, cookie := range cookies {
		if cookie != nil {
			req.AddCookie(cookie)
		}
	}
	return request(handler, req)
}

func completeRegistration(t *testing.T, s *Server, handler http.Handler, email, password string) *httptest.ResponseRecorder {
	t.Helper()
	sender, ok := s.mail.(*captureMailer)
	if !ok {
		sender = &captureMailer{}
		s.mail = sender
	}
	initial := postForm(handler, "/register", url.Values{"email": {email}, "password": {password}, "confirm_password": {password}})
	if initial.Code != 303 || initial.Header().Get("Location") != "/verify-email" || cookieNamed(initial, sessionCookieName) != nil {
		t.Fatalf("registration did not require email verification: %d %s", initial.Code, initial.Body.String())
	}
	result := emailForm(handler, "/verify-email", url.Values{"code": {sender.code(t)}}, cookieNamed(initial, emailChallengeCookie))
	if result.Code != 303 || cookieNamed(result, sessionCookieName) == nil {
		t.Fatalf("registration verification failed: %d %s", result.Code, result.Body.String())
	}
	return result
}

func unverifiedAccount(t *testing.T, s *Server, email string) User {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("Oldpass123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.store.CreateUser(email, string(hash))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestRegistrationRequiresBrowserBoundEmailCode(t *testing.T) {
	s, handler := securityServer(t)
	m := &captureMailer{}
	s.mail = m
	initial := postForm(handler, "/register", url.Values{"email": {"New@Example.com"}, "password": {"Newpass123"}, "confirm_password": {"Newpass123"}})
	challenge := cookieNamed(initial, emailChallengeCookie)
	if initial.Code != 303 || challenge == nil || !challenge.HttpOnly || !challenge.Secure || cookieNamed(initial, sessionCookieName) != nil {
		t.Fatal("registration bypassed verification or unsafe challenge cookie")
	}
	if _, _, err := s.store.UserByEmail("new@example.com"); err != ErrNotFound {
		t.Fatal("user exists before verification")
	}
	code := m.code(t)
	if !strings.Contains(m.messages[0].html, code) || !strings.Contains(m.messages[0].html, "<!DOCTYPE html>") {
		t.Fatal("registration did not send an HTML alternative")
	}
	c, err := s.store.emailChallenge(challenge.Value)
	if err != nil || c.CodeHash == code || c.PasswordHash == "Newpass123" || !passwordMatches(c.PasswordHash, "Newpass123") {
		t.Fatal("unsafe pending credentials")
	}
	for _, cookies := range [][]*http.Cookie{nil, {{Name: emailChallengeCookie, Value: strings.Repeat("a", 64)}}} {
		if result := emailForm(handler, "/verify-email", url.Values{"code": {code}}, cookies...); cookieNamed(result, sessionCookieName) != nil {
			t.Fatal("code accepted without browser challenge")
		}
	}
	wrong := "000000"
	if wrong == code {
		wrong = "000001"
	}
	if result := emailForm(handler, "/verify-email", url.Values{"code": {wrong}}, challenge); result.Code != 400 {
		t.Fatal("wrong code accepted")
	}
	result := emailForm(handler, "/verify-email", url.Values{"code": {code}}, challenge)
	if result.Code != 303 || result.Header().Get("Location") != "/" || cookieNamed(result, sessionCookieName) == nil {
		t.Fatalf("correct code rejected: %d", result.Code)
	}
	u, hash, err := s.store.UserByEmail("new@example.com")
	if err != nil || u.EmailVerifiedAt == "" || !passwordMatches(hash, "Newpass123") {
		t.Fatal("verified account not created correctly")
	}
	if result := emailForm(handler, "/verify-email", url.Values{"code": {code}}, challenge); cookieNamed(result, sessionCookieName) != nil {
		t.Fatal("code replay created session")
	}
	if result := authed(handler, "GET", "/api/me", nil, cookieNamed(result, sessionCookieName)); result.Code != 200 || !strings.Contains(result.Body.String(), `"email_verified":true`) {
		t.Fatal("verified session cannot access account")
	}
}

func TestLegacyAccountIsForcedToVerifyAndKeepsTasks(t *testing.T) {
	s, handler := securityServer(t)
	m := &captureMailer{}
	s.mail = m
	u := unverifiedAccount(t, s, "legacy@example.com")
	// Older identity imports preserved the original email casing.
	if _, err := s.store.db.Exec(`UPDATE users SET email = 'Legacy@Example.COM' WHERE id = ?`, u.ID); err != nil {
		t.Fatal(err)
	}
	task, err := s.store.Insert(u.ID, "历史任务")
	if err != nil {
		t.Fatal(err)
	}
	oldCookie := securitySession(t, s, u)
	login := postForm(handler, "/login", url.Values{"email": {u.Email}, "password": {"Oldpass123"}})
	cookie := cookieNamed(login, sessionCookieName)
	if login.Code != 303 || login.Header().Get("Location") != "/verify-email" {
		t.Fatal("legacy login not redirected")
	}
	for _, session := range []*http.Cookie{oldCookie, cookie} {
		for _, path := range []string{"/api/me", "/api/tasks", "/api/tasks/" + task.ID} {
			got := authed(handler, "GET", path, nil, session)
			if got.Code != 403 || !strings.Contains(got.Body.String(), "email_verification_required") {
				t.Fatalf("unverified API accessible: %s %d", path, got.Code)
			}
		}
		if got := authed(handler, "GET", "/", nil, session); got.Code != 302 || got.Header().Get("Location") != "/verify-email" {
			t.Fatal("unverified home accessible")
		}
		for method, path := range map[string]string{"POST": "/api/tasks", "PATCH": "/api/me", "DELETE": "/api/tasks/" + task.ID} {
			if got := authed(handler, method, path, strings.NewReader(`{}`), session); got.Code != 403 {
				t.Fatalf("unverified write accessible: %s %s %d", method, path, got.Code)
			}
		}
	}
	if got := authed(handler, "GET", "/verify-email", nil, cookie); got.Code != 200 || !strings.Contains(got.Body.String(), "历史任务会保留") {
		t.Fatal("verification page unavailable")
	}
	if len(m.messages) != 0 {
		t.Fatal("GET triggered unsolicited email")
	}
	sent := emailForm(handler, "/verify-email/send", url.Values{}, cookie)
	challenge := cookieNamed(sent, emailChallengeCookie)
	code := m.code(t)
	// A logged-out browser or a different login cannot complete this challenge.
	for _, sessions := range [][]*http.Cookie{{challenge}, {challenge, oldCookie}} {
		if got := emailForm(handler, "/verify-email", url.Values{"code": {code}}, sessions...); got.Code == 303 && got.Header().Get("Location") == "/" {
			t.Fatal("verification accepted from a different session")
		}
	}
	got := emailForm(handler, "/verify-email", url.Values{"code": {code}}, cookie, challenge)
	if got.Code != 303 || got.Header().Get("Location") != "/" {
		t.Fatalf("legacy verification failed: %d %s", got.Code, got.Body.String())
	}
	if got := authed(handler, "GET", "/api/tasks", nil, cookie); got.Code != 200 || !strings.Contains(got.Body.String(), task.ID) {
		t.Fatal("historical task lost after verification")
	}
	if got := authed(handler, "GET", "/api/me", nil, oldCookie); got.Code != 401 {
		t.Fatal("old pre-verification session not revoked")
	}
	again := postForm(handler, "/login", url.Values{"email": {u.Email}, "password": {"Oldpass123"}})
	if again.Header().Get("Location") != "/verify-email" {
		t.Fatal("default login verification was bypassed")
	}
}

func TestEmailCodesExpireLockAndCannotBeReplayedConcurrently(t *testing.T) {
	for _, scenario := range []string{"expired", "locked", "concurrent", "resend"} {
		t.Run(scenario, func(t *testing.T) {
			s, handler := securityServer(t)
			m := &captureMailer{}
			s.mail = m
			initial := postForm(handler, "/register", url.Values{"email": {"new@example.com"}, "password": {"Newpass123"}, "confirm_password": {"Newpass123"}})
			cookie := cookieNamed(initial, emailChallengeCookie)
			code := m.code(t)
			c, _ := s.store.emailChallenge(cookie.Value)
			switch scenario {
			case "expired":
				if _, err := s.store.db.Exec(`UPDATE email_challenges SET code_expires_at = 0`); err != nil {
					t.Fatal(err)
				}
			case "locked":
				wrong := "000000"
				if wrong == code {
					wrong = "000001"
				}
				for i := 0; i < emailCodeAttempts; i++ {
					if _, err := s.store.consumeEmailCode(cookie.Value, wrong, "", time.Now()); !errors.Is(err, errEmailCode) {
						t.Fatal("wrong code accepted")
					}
				}
			case "resend":
				if err := s.store.prepareEmailCode(c, sessionKey(cookie.Value+":999999"), "192.0.2.1", time.Now().Add(61*time.Second)); err != nil {
					t.Fatal(err)
				}
				if err := s.store.emailDelivered(c.TokenHash, sessionKey(cookie.Value+":999999")); err != nil {
					t.Fatal(err)
				}
				if code == "999999" {
					code = "000000"
				}
			case "concurrent":
				var wg sync.WaitGroup
				results := make(chan error, 2)
				for i := 0; i < 2; i++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						_, err := s.store.consumeEmailCode(cookie.Value, code, "", time.Now())
						results <- err
					}()
				}
				wg.Wait()
				close(results)
				successes := 0
				for err := range results {
					if err == nil {
						successes++
					}
				}
				if successes != 1 {
					t.Fatalf("concurrent verification successes = %d", successes)
				}
				return
			}
			if _, err := s.store.consumeEmailCode(cookie.Value, code, "", time.Now()); !errors.Is(err, errEmailCode) {
				t.Fatalf("invalid code accepted: %v", err)
			}
			if _, _, err := s.store.UserByEmail("new@example.com"); err != ErrNotFound {
				t.Fatal("invalid verification created account")
			}
		})
	}
}

func TestEmailDeliveryFailureLimitsAndCSRF(t *testing.T) {
	s, handler := securityServer(t)
	m := &captureMailer{err: errors.New("private SMTP failure")}
	s.mail = m
	initial := postForm(handler, "/register", url.Values{"email": {"new@example.com"}, "password": {"Newpass123"}, "confirm_password": {"Newpass123"}})
	cookie := cookieNamed(initial, emailChallengeCookie)
	if initial.Code != 503 || strings.Contains(initial.Body.String(), "private SMTP") || cookieNamed(initial, sessionCookieName) != nil {
		t.Fatal("delivery failure unsafe")
	}
	if got := emailForm(handler, "/verify-email", url.Values{"code": {m.code(t)}}, cookie); got.Code != 400 {
		t.Fatal("failed delivery code accepted")
	}
	if got := emailForm(handler, "/verify-email/send", url.Values{}, cookie); got.Code != 429 || got.Header().Get("Retry-After") == "" || len(m.messages) != 1 {
		t.Fatal("delivery cooldown missing")
	}
	for _, path := range []string{"/verify-email", "/verify-email/send"} {
		req := httptest.NewRequest("POST", path, strings.NewReader("code=000000"))
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://evil.example")
		if got := request(handler, req); got.Code != 403 {
			t.Fatal("cross-origin email request accepted")
		}
	}
	if _, _, err := s.store.UserByEmail("new@example.com"); err != ErrNotFound {
		t.Fatal("delivery failure created account")
	}
	c, _ := s.store.emailChallenge(cookie.Value)
	at := time.Now()
	for i := 1; i < 5; i++ {
		if err := s.store.prepareEmailCode(c, "new-hash", "192.0.2.1", at.Add(time.Duration(i)*61*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	var limited *emailRateError
	if err := s.store.prepareEmailCode(c, "new-hash", "192.0.2.1", at.Add(6*time.Minute)); !errors.As(err, &limited) || limited.retry <= time.Minute {
		t.Fatal("per-email hourly limit missing")
	}
}

func TestEmailIPLimitAndPersistenceAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "email.sqlite")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	at := time.Now()
	for i := 0; i < 20; i++ {
		token := fmt.Sprintf("token%d", i)
		c := emailChallenge{TokenHash: sessionKey(token), Email: fmt.Sprintf("user%d@example.com", i), Purpose: "register", PasswordHash: "hash", ExpiresAt: at.Add(emailChallengeTTL).Unix()}
		if err := store.createEmailChallenge(c); err != nil {
			t.Fatal(err)
		}
		if err := store.prepareEmailCode(c, sessionKey(token+":123456"), "192.0.2.1", at); err != nil {
			t.Fatal(err)
		}
		if err := store.emailDelivered(c.TokenHash, sessionKey(token+":123456")); err != nil {
			t.Fatal(err)
		}
	}
	_ = store.Close()
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.emailChallenge("token0")
	if err != nil || !c.Delivered {
		t.Fatal("pending code lost on restart")
	}
	c.Email = "another@example.com"
	var limited *emailRateError
	if err := store.prepareEmailCode(c, "new", "192.0.2.1", at); !errors.As(err, &limited) {
		t.Fatal("IP quota reset after restart")
	}
	if _, err := store.consumeEmailCode("token0", "123456", "", at); err != nil {
		t.Fatal("pending code unusable after restart:", err)
	}
}

func TestEmailVerificationMigratesExistingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	u, err := store.CreateUser("legacy@example.com", "existing-hash")
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.Insert(u.ID, "keep task")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateSession(u.ID, "existing-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`ALTER TABLE users DROP COLUMN email_verified_at`); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	loaded, err := store.UserBySession("existing-session")
	if err != nil || loaded.EmailVerifiedAt != "" || loaded.ID != u.ID {
		t.Fatal("existing account or session lost or silently verified")
	}
	if loadedTask, err := store.Get(task.ID); err != nil || loadedTask.UserID != u.ID {
		t.Fatal("migration changed task ownership")
	}
}

func TestLegacyEmailVerificationKeepsWeakPasswordReminder(t *testing.T) {
	s, handler := securityServer(t)
	m := &captureMailer{}
	s.mail = m
	hash, err := bcrypt.GenerateFromPassword([]byte("weak-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.store.CreateUser("weak@example.com", string(hash))
	if err != nil {
		t.Fatal(err)
	}
	login := postForm(handler, "/login", url.Values{"email": {u.Email}, "password": {"weak-password"}})
	cookie := cookieNamed(login, sessionCookieName)
	sent := emailForm(handler, "/verify-email/send", url.Values{}, cookie)
	verified := emailForm(handler, "/verify-email", url.Values{"code": {m.code(t)}}, cookie, cookieNamed(sent, emailChallengeCookie))
	if verified.Code != 303 || !reminderRequired(t, handler, cookie) {
		t.Fatal("email verification cleared legacy weak-password reminder")
	}
}
