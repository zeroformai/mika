package host

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func passwordRequest(handler http.Handler, cookie *http.Cookie, current, next, confirm string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"current_password": current, "new_password": next, "confirm_password": confirm})
	req := httptest.NewRequest(http.MethodPost, "/api/me/password", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return request(handler, req)
}

func TestChangePasswordPreservesLegacyLogin(t *testing.T) {
	for _, old := range []string{"oldpassword", "12345678", "short"} {
		t.Run(old, func(t *testing.T) {
			s, handler := securityServer(t)
			user := securityAccount(t, s, "legacy@example.com", old)
			other := securityAccount(t, s, "other@example.com", "other-password")
			cookie := securitySession(t, s, user)
			otherDevice := securitySession(t, s, user)
			otherCookie := securitySession(t, s, other)
			// Existing credentials need not satisfy the new password policy.
			login := postForm(handler, "/login", url.Values{"email": {user.Email}, "password": {old}})
			if login.Code != http.StatusSeeOther {
				t.Fatalf("legacy login failed: %d", login.Code)
			}
			if got := passwordRequest(handler, cookie, "wrong", "Newpass123", "Newpass123"); got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "原密码不正确") {
				t.Fatalf("wrong password = %d %s", got.Code, got.Body.String())
			}
			if got := passwordRequest(handler, cookie, old, "Newpass123", "Newpass124"); got.Code != http.StatusBadRequest {
				t.Fatalf("confirmation mismatch = %d", got.Code)
			}
			if got := authed(handler, http.MethodGet, "/api/me", nil, otherDevice); got.Code != http.StatusOK {
				t.Fatal("failed change revoked a session")
			}
			_, originalHash, _ := s.store.UserByEmail(user.Email)
			rec := passwordRequest(handler, cookie, old, "Newpass123", "Newpass123")
			if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("change = %d %s", rec.Code, rec.Body.String())
			}
			_, hash, err := s.store.UserByEmail(user.Email)
			if err != nil || hash == "Newpass123" || passwordMatches(hash, old) || !passwordMatches(hash, "Newpass123") {
				t.Fatal("incorrect password hash after change")
			}
			for _, session := range []*http.Cookie{otherDevice, cookieNamed(login, sessionCookieName)} {
				if got := authed(handler, http.MethodGet, "/api/me", nil, session); got.Code != http.StatusUnauthorized {
					t.Fatal("another device stayed signed in")
				}
			}
			for _, session := range []*http.Cookie{cookie, otherCookie} {
				if got := authed(handler, http.MethodGet, "/api/me", nil, session); got.Code != http.StatusOK {
					t.Fatal("current or unrelated account session was revoked")
				}
			}
			for password, expected := range map[string]int{old: http.StatusUnauthorized, "Newpass123": http.StatusSeeOther} {
				if got := postForm(handler, "/login", url.Values{"email": {user.Email}, "password": {password}}); got.Code != expected {
					t.Fatalf("login after change = %d, want %d", got.Code, expected)
				}
			}
			// A stale password check from an overlapping request cannot overwrite
			// the new credential, even if it still has the current session token.
			if err := s.store.ChangePassword(user.ID, originalHash, "stale", sessionKey(cookie.Value)); !errors.Is(err, ErrNotFound) {
				t.Fatalf("stale update = %v", err)
			}
		})
	}
}

func TestPasswordCreationPolicy(t *testing.T) {
	for _, value := range []string{"1234567", "12345678", "abcdefgh", "中文密码中文密码", "abcdefg!", strings.Repeat("a", 72) + "1"} {
		if passwordProblem(value) == "" {
			t.Fatalf("weak password accepted")
		}
	}
	for _, value := range []string{"Abcdefg1", "abcdefgh123", "含中文abc123", strings.Repeat("a", 71) + "1"} {
		if message := passwordProblem(value); message != "" {
			t.Fatalf("valid password rejected: %s", message)
		}
	}
	s, handler := securityServer(t)
	user := securityAccount(t, s, "password@example.com", "old-password")
	cookie := securitySession(t, s, user)
	for _, value := range []string{"short1", "12345678", "abcdefgh", strings.Repeat("a", 72) + "1"} {
		if got := passwordRequest(handler, cookie, "old-password", value, value); got.Code != http.StatusBadRequest {
			t.Fatalf("weak password change = %d", got.Code)
		}
		got := postForm(handler, "/register", url.Values{"email": {"new@example.com"}, "password": {value}, "confirm_password": {value}})
		if got.Code != http.StatusBadRequest {
			t.Fatalf("weak registration = %d", got.Code)
		}
	}
	if got := passwordRequest(handler, nil, "old-password", "Newpass123", "Newpass123"); got.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated change = %d", got.Code)
	}
	for _, body := range []string{`{}`, `{"current_password":1}`, `{} {}`, strings.Repeat("a", maxCredentialBytes+1)} {
		req := httptest.NewRequest(http.MethodPost, "/api/me/password", strings.NewReader(body))
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		if got := request(handler, req); got.Code != http.StatusBadRequest {
			t.Fatalf("malformed body = %d", got.Code)
		}
	}
	for i := 0; i < authAccountAttempts; i++ {
		release, retry := s.authLimits.acquire("192.0.2.1", user.Email, time.Now())
		if retry != 0 {
			t.Fatal(retry)
		}
		release()
	}
	if got := passwordRequest(handler, cookie, "old-password", "Newpass123", "Newpass123"); got.Code != http.StatusTooManyRequests || got.Header().Get("Retry-After") == "" {
		t.Fatalf("password attempt limit = %d %s", got.Code, got.Body.String())
	}
}
