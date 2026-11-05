package host

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"
	"time"
)

func reminderRequired(t *testing.T, handler http.Handler, cookie *http.Cookie) bool {
	t.Helper()
	rec := authed(handler, http.MethodGet, "/api/me", nil, cookie)
	var profile struct {
		Required bool `json:"password_upgrade_required"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &profile); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("profile = %d %s, %v", rec.Code, rec.Body.String(), err)
	}
	return profile.Required
}

func TestPasswordReminderAfterLogin(t *testing.T) {
	for _, tc := range []struct {
		password string
		required bool
	}{
		{"oldpassword", true}, {"12345678", true}, {"short", true}, {"Current123", false},
	} {
		t.Run(tc.password, func(t *testing.T) {
			s, handler := securityServer(t)
			user := securityAccount(t, s, "legacy@example.com", tc.password)
			// Exercise repeated password-only logins; email-protected login has
			// separate coverage for preserving this session reminder.
			if got := accountSecurityRequest(handler, securitySession(t, s, user), `{"login_email_verification":false}`); got.Code != http.StatusOK {
				t.Fatalf("disable login verification: %d", got.Code)
			}
			login := postForm(handler, "/login", url.Values{"email": {user.Email}, "password": {tc.password}})
			if login.Code != http.StatusSeeOther {
				t.Fatalf("login = %d", login.Code)
			}
			cookie := cookieNamed(login, sessionCookieName)
			if got := reminderRequired(t, handler, cookie); got != tc.required {
				t.Fatalf("reminder = %v, want %v", got, tc.required)
			}
			if tc.required {
				// Skipping the current prompt must not clear password eligibility
				// in this browser or in another browser.
				otherLogin := postForm(handler, "/login", url.Values{"email": {user.Email}, "password": {tc.password}})
				otherCookie := cookieNamed(otherLogin, sessionCookieName)
				if got := authed(handler, http.MethodPost, "/api/me/password-reminder/dismiss", nil, cookie); got.Code != http.StatusOK {
					t.Fatalf("dismiss = %d", got.Code)
				}
				if !reminderRequired(t, handler, cookie) || !reminderRequired(t, handler, otherCookie) {
					t.Fatal("skipping cleared the password reminder")
				}
				login = postForm(handler, "/login", url.Values{"email": {user.Email}, "password": {tc.password}})
				cookie = cookieNamed(login, sessionCookieName)
				if !reminderRequired(t, handler, cookie) {
					t.Fatal("a new weak-password login did not show the reminder")
				}
				if rec := passwordRequest(handler, cookie, tc.password, "Updated123", "Updated123"); rec.Code != http.StatusOK {
					t.Fatalf("change password = %d %s", rec.Code, rec.Body.String())
				}
				if reminderRequired(t, handler, cookie) {
					t.Fatal("reminder remained after changing the password")
				}
				login = postForm(handler, "/login", url.Values{"email": {user.Email}, "password": {"Updated123"}})
				if reminderRequired(t, handler, cookieNamed(login, sessionCookieName)) {
					t.Fatal("strong-password login showed a reminder")
				}
			}
		})
	}
	s, handler := securityServer(t)
	if rec := authed(handler, http.MethodPost, "/api/me/password-reminder/dismiss", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated dismissal = %d", rec.Code)
	}
	registration := completeRegistration(t, s, handler, "new@example.com", "Registered123")
	if registration.Code != http.StatusSeeOther || reminderRequired(t, handler, cookieNamed(registration, sessionCookieName)) {
		t.Fatal("newly registered account showed a reminder")
	}
}

func TestPasswordReminderSessionMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	user, err := store.CreateUser("legacy@example.com", "existing-hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateSession(user.ID, "existing-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`ALTER TABLE sessions DROP COLUMN password_upgrade_required`); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.UserBySession("existing-session"); err != nil || got.PasswordUpgradeRequired {
		t.Fatalf("existing session not preserved: %v", err)
	}
	if err := store.replaceSessionWithPasswordStatus(user.ID, "weak-session", "", time.Now().Add(time.Hour), true); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.UserBySession("weak-session"); err != nil || !got.PasswordUpgradeRequired {
		t.Fatalf("session reminder not persisted: %v", err)
	}
}
