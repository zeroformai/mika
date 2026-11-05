package host

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpdateProfile(t *testing.T) {
	s, handler := securityServer(t)
	owner := securityAccount(t, s, "profile@example.com", "profile-password")
	other := securityAccount(t, s, "other@example.com", "other-password")
	cookie := securitySession(t, s, owner)
	if got := authed(handler, http.MethodPatch, "/api/me", strings.NewReader(`{"username":"冒用"}`), nil); got.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated update = %d", got.Code)
	}
	for _, body := range []string{
		`{}`, `{"username":"   "}`, `{"username":"a\nb"}`, `{"username":"a\u0000b"}`,
		`{"username":"` + strings.Repeat("名", 33) + `"}`, `{"username":123}`,
		`{"username":"名字","id":"` + other.ID + `"}`, `{"username":"名字"} {}`,
		`{"username":"` + strings.Repeat("a", 1024) + `"}`,
	} {
		if got := authed(handler, http.MethodPatch, "/api/me", strings.NewReader(body), cookie); got.Code != http.StatusBadRequest {
			t.Fatalf("invalid update = %d: %s", got.Code, body)
		}
	}
	rec := authed(handler, http.MethodPatch, "/api/me", strings.NewReader(`{"username":"  Alice 🌸  "}`), cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("update = %d: %s", rec.Code, rec.Body.String())
	}
	var profile map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &profile); err != nil {
		t.Fatal(err)
	}
	if profile["username"] != "Alice 🌸" || profile["id"] != owner.ID || profile["email"] != owner.Email {
		t.Fatalf("updated profile = %#v", profile)
	}
	// A fresh request re-reads the session from SQLite, rather than using the
	// response's in-memory user. The other account and credentials stay intact.
	rec = authed(handler, http.MethodGet, "/api/me", nil, cookie)
	if err := json.Unmarshal(rec.Body.Bytes(), &profile); err != nil || profile["username"] != "Alice 🌸" {
		t.Fatalf("fresh profile = %s, %v", rec.Body.String(), err)
	}
	unchanged, hash, err := s.store.UserByEmail(other.Email)
	if err != nil || unchanged.Username != "" || !passwordMatches(hash, "other-password") {
		t.Fatalf("other account changed: %#v, %v", unchanged, err)
	}
	_, hash, err = s.store.UserByEmail(owner.Email)
	if err != nil || !passwordMatches(hash, "profile-password") {
		t.Fatal("profile update changed the password")
	}
}

func TestUsernameMigrationAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	user, err := store.CreateUser("legacy@example.com", "existing-hash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`ALTER TABLE users DROP COLUMN username`); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateUsername(user.ID, "MigratedName"); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, hash, err := store.UserByEmail(user.Email)
	if err != nil || got.Username != "MigratedName" || hash != "existing-hash" {
		t.Fatalf("reopened profile = %#v, %v", got, err)
	}
}

func TestLegacyChineseUsernameCompatibility(t *testing.T) {
	s, handler := securityServer(t)
	owner := securityAccount(t, s, "legacy-profile@example.com", "profile-password")
	other := securityAccount(t, s, "new-profile@example.com", "other-password")
	otherCookie := securitySession(t, s, other)
	patch := func(name string, cookie *http.Cookie, want int) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"username": name})
		rec := authed(handler, http.MethodPatch, "/api/me", strings.NewReader(string(body)), cookie)
		if rec.Code != want {
			t.Fatalf("save %q = %d: %s", name, rec.Code, rec.Body.String())
		}
	}
	for _, legacy := range []string{"海棠 🌸", "繁體名字", "𠮷", "  旧名字  "} {
		t.Run(legacy, func(t *testing.T) {
			// Simulate a value saved by the old release, before new-name rules.
			if _, err := s.store.db.Exec(`UPDATE users SET username = ?, login_email_verification = 0, updated_at = '2000-01-01T00:00:00Z' WHERE id = ?`, legacy, owner.ID); err != nil {
				t.Fatal(err)
			}
			login := postForm(handler, "/login", url.Values{"email": {owner.Email}, "password": {"profile-password"}})
			cookie := cookieNamed(login, sessionCookieName)
			if login.Code != http.StatusSeeOther || cookie == nil {
				t.Fatalf("legacy login = %d %s", login.Code, login.Body.String())
			}
			for _, path := range []string{"/", "/api/me", "/api/tasks"} {
				if rec := authed(handler, http.MethodGet, path, nil, cookie); rec.Code != http.StatusOK {
					t.Fatalf("legacy account %s = %d", path, rec.Code)
				}
			}
			var profile map[string]any
			me := authed(handler, http.MethodGet, "/api/me", nil, cookie)
			if err := json.Unmarshal(me.Body.Bytes(), &profile); err != nil || profile["username"] != legacy {
				t.Fatalf("legacy display = %s, %v", me.Body.String(), err)
			}
			// Old and new clients may submit the same value; neither rewrites it.
			patch(legacy, cookie, http.StatusOK)
			if err := s.store.UpdateUsername(owner.ID, legacy); err != nil {
				t.Fatal(err)
			}
			for _, changed := range []string{"新的名字", legacy + "1", "Alice中文"} {
				patch(changed, cookie, http.StatusBadRequest)
				if err := s.store.UpdateUsername(owner.ID, changed); err == nil {
					t.Fatalf("store accepted Chinese rename %q", changed)
				}
			}
			// Compatibility applies only to this account's current stored value.
			patch(legacy, otherCookie, http.StatusBadRequest)
			if err := s.store.UpdateUsername(other.ID, legacy); err == nil {
				t.Fatal("store copied another account's legacy username")
			}
			stored, hash, err := s.store.UserByEmail(owner.Email)
			if err != nil || stored.Username != legacy || stored.UpdatedAt != "2000-01-01T00:00:00Z" || !passwordMatches(hash, "profile-password") {
				t.Fatalf("legacy profile changed: %#v, %v", stored, err)
			}
			patch("Alice 🌸", cookie, http.StatusOK)
			patch(legacy, cookie, http.StatusBadRequest)
			if err := s.store.UpdateUsername(owner.ID, legacy); err == nil {
				t.Fatal("store restored former Chinese username")
			}
		})
	}
}

func TestLegacyChineseUsernameSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-profile.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	user, err := store.CreateUser("old-profile@example.com", "existing-hash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE users SET username = '旧中文名字' WHERE id = ?`, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateSession(user.ID, "existing-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, hash, err := store.UserByEmail(user.Email)
	if err != nil || got.Username != "旧中文名字" || hash != "existing-hash" {
		t.Fatalf("legacy profile after reopen = %#v, %v", got, err)
	}
	sessionUser, err := store.UserBySession("existing-session")
	if err != nil || sessionUser.Username != "旧中文名字" {
		t.Fatalf("existing session after reopen = %#v, %v", sessionUser, err)
	}
	if err := store.UpdateUsername(user.ID, "旧中文名字"); err != nil {
		t.Fatal(err)
	}
}
