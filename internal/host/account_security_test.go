package host

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func accountSecurityRequest(handler http.Handler, cookie *http.Cookie, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPatch, "/api/me/security", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return request(handler, req)
}

func TestAccountLoginEmailVerificationSetting(t *testing.T) {
	s, handler := securityServer(t)
	user := securityAccount(t, s, "settings@example.com", "Password123")
	other := securityAccount(t, s, "other@example.com", "Password123")
	cookie := securitySession(t, s, user)
	if !user.LoginEmailVerification {
		t.Fatal("new account must default to email verification on login")
	}
	if got := accountSecurityRequest(handler, nil, `{"login_email_verification":false}`); got.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated setting update: %d", got.Code)
	}
	for _, body := range []string{`{}`, `{"login_email_verification":null}`, `{"login_email_verification":"false"}`, `{"login_email_verification":0}`, `{"login_email_verification":false,"user_id":"other"}`, `{"login_email_verification":false} {}`, `{"login_email_verification":`} {
		if got := accountSecurityRequest(handler, cookie, body); got.Code != http.StatusBadRequest {
			t.Fatalf("invalid settings accepted: %s: %d", body, got.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPatch, "/api/me/security", strings.NewReader(`{"login_email_verification":false}`))
	req.AddCookie(cookie)
	if got := request(handler, req); got.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("non-JSON setting update: %d", got.Code)
	}
	req = httptest.NewRequest(http.MethodPatch, "/api/me/security", strings.NewReader(`{"login_email_verification":false}`))
	req.AddCookie(cookie)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	if got := request(handler, req); got.Code != http.StatusForbidden {
		t.Fatalf("cross-origin setting update: %d", got.Code)
	}
	for _, enabled := range []bool{false, true} {
		body, _ := json.Marshal(map[string]bool{"login_email_verification": enabled})
		got := accountSecurityRequest(handler, cookie, string(body))
		if got.Code != http.StatusOK {
			t.Fatalf("setting update: %d %s", got.Code, got.Body.String())
		}
		loaded, _, err := s.store.UserByEmail(user.Email)
		if err != nil || loaded.LoginEmailVerification != enabled {
			t.Fatalf("setting not saved: %+v, %v", loaded, err)
		}
		profile := authed(handler, "GET", "/api/me", nil, cookie)
		var account struct {
			LoginEmailVerification bool `json:"login_email_verification"`
		}
		if err := json.Unmarshal(profile.Body.Bytes(), &account); err != nil || account.LoginEmailVerification != enabled {
			t.Fatalf("profile setting: %s, %v", profile.Body.String(), err)
		}
		login := postForm(handler, "/login", url.Values{"email": {user.Email}, "password": {"Password123"}})
		if login.Header().Get("Location") != authDestination(!enabled) {
			t.Fatalf("setting did not control next login: %d %s", login.Code, login.Header().Get("Location"))
		}
		want := http.StatusOK
		if enabled {
			want = http.StatusForbidden
		}
		if got := authed(handler, "GET", "/api/me", nil, cookieNamed(login, sessionCookieName)); got.Code != want {
			t.Fatalf("next login access: %d, want %d", got.Code, want)
		}
	}
	loaded, _, err := s.store.UserByEmail(other.Email)
	if err != nil || !loaded.LoginEmailVerification {
		t.Fatal("setting update changed another account")
	}
}

func TestEveryLoginRequiresItsOwnEmailVerification(t *testing.T) {
	s, handler := securityServer(t)
	m := s.mail.(*captureMailer)
	user := securityAccount(t, s, "login@example.com", "oldpassword")
	otherDevice := securitySession(t, s, user)
	var sessions, challenges []*http.Cookie
	var codes []string
	for i := 0; i < 2; i++ {
		login := postForm(handler, "/login", url.Values{"email": {user.Email}, "password": {"oldpassword"}})
		cookie := cookieNamed(login, sessionCookieName)
		if login.Code != http.StatusSeeOther || login.Header().Get("Location") != "/verify-email" || cookie == nil {
			t.Fatalf("login bypassed verification: %d", login.Code)
		}
		sessions = append(sessions, cookie)
		for _, path := range []string{"/", "/login", "/register"} {
			got := authed(handler, "GET", path, nil, cookie)
			if got.Header().Get("Location") != "/verify-email" {
				t.Fatalf("pending session escaped via %s", path)
			}
		}
		for _, path := range []string{"/api/me", "/api/tasks", "/api/me/github"} {
			if got := authed(handler, "GET", path, nil, cookie); got.Code != http.StatusForbidden {
				t.Fatalf("pending API %s: %d", path, got.Code)
			}
		}
		if got := accountSecurityRequest(handler, cookie, `{"login_email_verification":false}`); got.Code != http.StatusForbidden {
			t.Fatal("pending login can disable its verification requirement")
		}
		page := authed(handler, "GET", "/verify-email", nil, cookie)
		if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "验证登录身份") {
			t.Fatal("missing login verification page")
		}
		// Simulate the cooldown passing for the second browser.
		if i > 0 {
			if _, err := s.store.db.Exec(`DELETE FROM email_send_limits WHERE key LIKE 'cooldown:%'`); err != nil {
				t.Fatal(err)
			}
		}
		sent := emailForm(handler, "/verify-email/send", url.Values{}, cookie)
		challenge := cookieNamed(sent, emailChallengeCookie)
		if sent.Code != http.StatusSeeOther || challenge == nil {
			t.Fatalf("send code: %d %s", sent.Code, sent.Body.String())
		}
		challenges = append(challenges, challenge)
		codes = append(codes, m.code(t))
	}
	if !strings.Contains(m.messages[0].html, "您正在登录 Mika 账号") {
		t.Fatal("email must explain login verification")
	}
	wrong := "000000"
	if wrong == codes[0] {
		wrong = "000001"
	}
	if got := emailForm(handler, "/verify-email", url.Values{"code": {wrong}}, sessions[0], challenges[0]); got.Code != http.StatusBadRequest {
		t.Fatal("wrong login code accepted")
	}
	if got := emailForm(handler, "/verify-email", url.Values{"code": {codes[0]}}, sessions[1], challenges[0]); got.Code != http.StatusBadRequest {
		t.Fatal("login code accepted in another browser")
	}
	// Changing the account preference elsewhere must not release pending logins.
	if got := accountSecurityRequest(handler, otherDevice, `{"login_email_verification":false}`); got.Code != http.StatusOK {
		t.Fatal("could not change preference from signed-in device")
	}
	if got := authed(handler, "GET", "/api/me", nil, sessions[0]); got.Code != http.StatusForbidden {
		t.Fatal("preference change bypassed pending verification")
	}
	for i, cookie := range sessions {
		got := emailForm(handler, "/verify-email", url.Values{"code": {codes[i]}}, cookie, challenges[i])
		if got.Code != http.StatusSeeOther || got.Header().Get("Location") != "/" {
			t.Fatalf("complete login: %d %s", got.Code, got.Body.String())
		}
		if !reminderRequired(t, handler, cookie) {
			t.Fatal("email verification lost weak password reminder")
		}
		if _, err := s.store.emailChallenge(challenges[i].Value); err != ErrNotFound {
			t.Fatal("consumed login challenge remains reusable")
		}
		if got := authed(handler, "GET", "/api/me", nil, otherDevice); got.Code != http.StatusOK {
			t.Fatal("login verification revoked another signed-in device")
		}
	}
	if got := authed(handler, "GET", "/api/me", nil, sessions[0]); got.Code != http.StatusOK {
		t.Fatal("second verified login revoked the first")
	}
	if got := accountSecurityRequest(handler, otherDevice, `{"login_email_verification":true}`); got.Code != http.StatusOK {
		t.Fatal("could not re-enable verification")
	}
	again := postForm(handler, "/login", url.Values{"email": {user.Email}, "password": {"oldpassword"}})
	if got := authed(handler, "GET", "/api/me", nil, cookieNamed(again, sessionCookieName)); got.Code != http.StatusForbidden {
		t.Fatal("earlier verification bypassed a later login")
	}
	logout := authed(handler, "POST", "/logout", nil, cookieNamed(again, sessionCookieName))
	if logout.Code != http.StatusSeeOther {
		t.Fatal("pending login cannot log out")
	}
	if got := authed(handler, "GET", "/api/me", nil, cookieNamed(again, sessionCookieName)); got.Code != http.StatusUnauthorized {
		t.Fatal("pending login remains after logout")
	}
}

func TestLoginEmailVerificationMigrationAndPersistence(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "account.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	user, err := store.CreateUser("old@example.com", "existing-hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateSession(user.ID, "existing-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{`ALTER TABLE users DROP COLUMN login_email_verification`, `ALTER TABLE sessions DROP COLUMN email_verification_required`} {
		if _, err := store.db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	_ = store.Close()
	store, err = Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := store.UserBySession("existing-session")
	if err != nil || !loaded.LoginEmailVerification || loaded.EmailVerificationRequired {
		t.Fatalf("migration failed: %+v, %v", loaded, err)
	}
	if _, err := store.db.Exec(`UPDATE users SET login_email_verification = 0 WHERE id = ?`, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.replaceSessionWithVerification(user.ID, "pending-session", "", time.Now().Add(time.Hour), true, true); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	store, err = Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err = store.UserBySession("pending-session")
	if err != nil || loaded.LoginEmailVerification || !loaded.EmailVerificationRequired || !loaded.PasswordUpgradeRequired {
		t.Fatalf("state not persisted: %+v, %v", loaded, err)
	}
	newUser, err := store.CreateUser("new@example.com", "existing-hash")
	if err != nil || !newUser.LoginEmailVerification {
		t.Fatal("new accounts do not default to enabled after migration")
	}
}
