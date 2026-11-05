package host

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReferrerPolicyAllowsLoginOrigin(t *testing.T) {
	rec := httptest.NewRecorder()
	withHeaders(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if got := rec.Header().Get("Referrer-Policy"); got != "same-origin" {
		t.Fatalf("Referrer-Policy = %q", got)
	}
}

func TestSecureCookie(t *testing.T) {
	if !secureCookie("127.0.0.1") || !secureCookie("localhost") {
		t.Fatal("loopback cookie should be secure")
	}
	if secureCookie("0.0.0.0") || secureCookie("192.168.1.5") {
		t.Fatal("non-loopback cookie should leave Secure unset")
	}
}

func TestAuthGatesTasksByUser(t *testing.T) {
	store := openTestStore(t)
	dir := t.TempDir()
	staticDir := filepath.Join(dir, "static")
	if err := writeIndex(staticDir); err != nil {
		t.Fatal(err)
	}
	server := &Server{
		cfg: Config{
			DataDir:   dir,
			StaticDir: staticDir,
			Host:      "127.0.0.1",
			Port:      "8765",
		},
		store: store,
		rt:    &Runtime{err: context.Canceled},
	}
	handler := server.routes()

	rec := request(handler, httptest.NewRequest(http.MethodGet, "/api/tasks", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("tasks status = %d", rec.Code)
	}
	rec = request(handler, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login" {
		t.Fatalf("home = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	rec = request(handler, httptest.NewRequest(http.MethodGet, "/login", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "注册") {
		t.Fatalf("login page = %d %s", rec.Code, rec.Body.String())
	}

	rec = postForm(handler, "/register", url.Values{"email": {"a@example.com"}, "password": {"short"}, "confirm_password": {"short"}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "密码至少要 8 位") {
		t.Fatalf("short password = %d %s", rec.Code, rec.Body.String())
	}

	rec = completeRegistration(t, server, handler, "a@example.com", "password-a1")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("register = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	session := cookieNamed(rec, sessionCookieName)
	if session == nil || session.Value == "" || !session.HttpOnly {
		t.Fatalf("session = %#v", session)
	}

	mine := authed(handler, http.MethodPost, "/api/tasks", strings.NewReader(`{"title":"我的任务"}`), session)
	if mine.Code != http.StatusServiceUnavailable {
		t.Fatalf("create = %d %s", mine.Code, mine.Body.String())
	}
	var created struct {
		Task taskView `json:"task"`
	}
	if err := json.Unmarshal(mine.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	listed := authed(handler, http.MethodGet, "/api/tasks", nil, session)
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), created.Task.ID) {
		t.Fatalf("list = %d %s", listed.Code, listed.Body.String())
	}

	otherReg := completeRegistration(t, server, handler, "b@example.com", "password-b1")
	otherCookie := cookieNamed(otherReg, sessionCookieName)
	if otherReg.Code != http.StatusSeeOther || otherCookie == nil {
		t.Fatalf("other register = %d", otherReg.Code)
	}
	other := authed(handler, http.MethodGet, "/api/tasks/"+created.Task.ID, nil, otherCookie)
	if other.Code != http.StatusNotFound {
		t.Fatalf("other user = %d %s", other.Code, other.Body.String())
	}

	me := authed(handler, http.MethodGet, "/api/me", nil, session)
	if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), "a@example.com") {
		t.Fatalf("me = %d %s", me.Code, me.Body.String())
	}

	wrong := postForm(handler, "/login", url.Values{"email": {"a@example.com"}, "password": {"nope-nope"}})
	if wrong.Code != http.StatusUnauthorized || cookieNamed(wrong, sessionCookieName) != nil || !strings.Contains(wrong.Body.String(), "邮箱或密码不正确") {
		t.Fatalf("wrong password = %d cookies = %v body = %s", wrong.Code, wrong.Result().Cookies(), wrong.Body.String())
	}
	taken := postForm(handler, "/register", url.Values{"email": {"A@Example.com"}, "password": {"password-c1"}, "confirm_password": {"password-c1"}})
	if taken.Code != http.StatusConflict || !strings.Contains(taken.Body.String(), "这个邮箱已经注册") {
		t.Fatalf("duplicate = %d %s", taken.Code, taken.Body.String())
	}

	cross := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{"email": {"a@example.com"}, "password": {"password-a1"}}.Encode()))
	cross.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cross.Header.Set("Origin", "https://evil.example")
	cross.Host = "agent.example"
	rec = request(handler, cross)
	if rec.Code != http.StatusForbidden || cookieNamed(rec, sessionCookieName) != nil {
		t.Fatalf("cross origin = %d", rec.Code)
	}

	logout := authed(handler, http.MethodPost, "/logout", nil, session)
	if logout.Code != http.StatusSeeOther || logout.Header().Get("Location") != "/login" {
		t.Fatalf("logout = %d %s", logout.Code, logout.Header().Get("Location"))
	}
	cleared := cookieNamed(logout, sessionCookieName)
	if cleared == nil || cleared.Value != "" || cleared.MaxAge > 0 {
		t.Fatalf("cleared = %#v", cleared)
	}
	again := authed(handler, http.MethodGet, "/api/tasks", nil, session)
	if again.Code != http.StatusUnauthorized {
		t.Fatalf("logged out = %d", again.Code)
	}
}

func request(handler http.Handler, req *http.Request) *httptest.ResponseRecorder {
	if req.Host == "example.com" {
		req.Host = "127.0.0.1:8765"
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func postForm(handler http.Handler, path string, values url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return request(handler, req)
}

func authed(handler http.Handler, method, target string, body io.Reader, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, body)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return request(handler, req)
}

func cookieNamed(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func writeIndex(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!DOCTYPE html><title>Mika</title>"), 0o644)
}
