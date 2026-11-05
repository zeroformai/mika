package host

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCaptchaRequiredForBothAuthActions(t *testing.T) {
	for _, action := range []string{"login", "register"} {
		t.Run(action, func(t *testing.T) {
			s, handler := securityServer(t)
			s.cfg.CaptchaEnabled = true
			securityAccount(t, s, "existing@example.com", "valid-password1")
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "POST" || r.URL.Path != "/captcha/v1/siteverify" || r.Header.Get("Authorization") != "Bearer private-test-secret" || r.Header.Get("Origin") != "" {
					t.Error("incorrect private verification request")
				}
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body["ip"] != "192.0.2.1" || body["action"] != action {
					t.Errorf("wrong token binding: %v", body)
				}
				// Model one accepted, single-use token; subsequent use must fail.
				writeJSON(w, 200, map[string]bool{"success": body["token"] == strings.Repeat("a", 64) && calls == 1})
			}))
			defer upstream.Close()
			s.captcha = &captchaService{url: upstream.URL, secret: "private-test-secret", client: upstream.Client()}
			email := "existing@example.com"
			if action == "register" {
				email = "new@example.com"
			}
			form := url.Values{"email": {email}, "password": {"valid-password1"}}
			if action == "register" {
				form.Set("confirm_password", "valid-password1")
			}
			for _, tokens := range [][]string{nil, {""}, {"invalid"}, {strings.Repeat("a", 64), strings.Repeat("b", 64)}} {
				form["captcha_token"] = tokens
				rec := postForm(handler, "/"+action, form)
				if rec.Code != http.StatusBadRequest || cookieNamed(rec, sessionCookieName) != nil {
					t.Fatalf("malformed or missing captcha accepted: %d", rec.Code)
				}
			}
			form["captcha_token"] = []string{strings.Repeat("a", 64)}
			if rec := postForm(handler, "/"+action+"?captcha_token=leaked", form); rec.Code != 400 || calls != 0 {
				t.Fatal("query token accepted or invalid tokens reached verifier")
			}
			if action == "register" {
				if _, _, err := s.store.UserByEmail(email); err != ErrNotFound {
					t.Fatal("account created without captcha")
				}
			}
			rec := postForm(handler, "/"+action, form)
			cookieName := sessionCookieName
			if action == "register" {
				cookieName = emailChallengeCookie
			}
			if rec.Code != http.StatusSeeOther || cookieNamed(rec, cookieName) == nil {
				t.Fatalf("valid token rejected: %d %s", rec.Code, rec.Body.String())
			}
			replay := postForm(handler, "/"+action, form)
			if replay.Code != http.StatusBadRequest || cookieNamed(replay, sessionCookieName) != nil || !strings.Contains(replay.Body.String(), "安全验证已失效") {
				t.Fatalf("replay accepted: %d", replay.Code)
			}
		})
	}
}

func TestCaptchaVerifierFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"rejected", `{"success":false}`, 200},
		{"missing result", `{}`, 200},
		{"wrong result type", `{"success":"true"}`, 200},
		{"bad JSON", `not json`, 200},
		{"wrong secret", `{"success":true}`, 401},
		{"service failure", `{"success":true}`, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, handler := securityServer(t)
			s.cfg.CaptchaEnabled = true
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer upstream.Close()
			s.captcha = &captchaService{url: upstream.URL, secret: "private-test-secret", client: upstream.Client()}
			rec := postForm(handler, "/register", url.Values{
				"email": {"new@example.com"}, "password": {"valid-password1"}, "confirm_password": {"valid-password1"}, "captcha_token": {strings.Repeat("a", 64)},
			})
			want := http.StatusServiceUnavailable
			if tc.name == "rejected" {
				want = http.StatusBadRequest
			}
			if rec.Code != want || cookieNamed(rec, sessionCookieName) != nil || strings.Contains(rec.Body.String(), "private-test-secret") {
				t.Fatalf("unexpected failure handling: %d", rec.Code)
			}
			if _, _, err := s.store.UserByEmail("new@example.com"); err != ErrNotFound {
				t.Fatal("account created on failed verification")
			}
			// A missing or stopped child also cannot bypass verification.
			upstream.Close()
			for _, service := range []*captchaService{s.captcha, nil} {
				s.captcha = service
				rec = postForm(handler, "/login", url.Values{
					"email": {"new@example.com"}, "password": {"valid-password1"}, "captcha_token": {strings.Repeat("a", 64)},
				})
				if rec.Code != 503 {
					t.Fatalf("unavailable service: %d", rec.Code)
				}
			}
		})
	}
}

func TestCaptchaProxyProtectsPrivateRoutesAndHeaders(t *testing.T) {
	s, handler := securityServer(t)
	s.cfg.CaptchaEnabled = true
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if got := r.Header.Get("X-Forwarded-For"); got != "192.0.2.1" {
			t.Errorf("trusted wrong client IP %q", got)
		}
		for _, name := range []string{"Authorization", "Cookie", "Origin", "Forwarded"} {
			if r.Header.Get(name) != "" {
				t.Errorf("forwarded sensitive header %s", name)
			}
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	defer upstream.Close()
	s.captcha = &captchaService{url: upstream.URL, client: upstream.Client()}
	req := httptest.NewRequest("POST", "/captcha/v1/verify", strings.NewReader(`{"action":"login"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://127.0.0.1:8765")
	req.Header.Set("X-Forwarded-For", "203.0.113.99")
	req.Header.Set("Forwarded", "for=203.0.113.99")
	req.Header.Set("Authorization", "Bearer browser-supplied-secret")
	req.Header.Set("Cookie", "mika-session=private")
	if rec := request(handler, req); rec.Code != 200 || calls != 1 {
		t.Fatalf("proxy = %d, calls = %d", rec.Code, calls)
	}
	for _, path := range []string{"/captcha/v1/siteverify", "/captcha/v1/reputation", "/captcha/v1/unknown", "/captcha/assets/../src/core.js"} {
		rec := postForm(handler, path, url.Values{})
		if rec.Code == 200 || calls != 1 {
			t.Fatalf("private route forwarded: %s = %d", path, rec.Code)
		}
	}
	cross := httptest.NewRequest("POST", "/captcha/v1/verify", strings.NewReader(`{}`))
	cross.Header.Set("Origin", "https://evil.example")
	if rec := request(handler, cross); rec.Code != 403 || calls != 1 {
		t.Fatal("cross-origin request reached captcha")
	}
	large := httptest.NewRequest("POST", "/captcha/v1/verify", strings.NewReader(strings.Repeat("x", 65537)))
	if rec := request(handler, large); rec.Code != 413 || calls != 1 {
		t.Fatal("oversized request reached captcha")
	}
}

func TestCaptchaProxyForwardsPowBrowserContext(t *testing.T) {
	s, handler := securityServer(t)
	s.cfg.CaptchaEnabled = true
	body := `{"hints":{"dpr":1,"sw":1920,"sh":1080,"tz":-480,"lang":["zh-CN"]}}`
	headers := map[string]string{
		"User-Agent": "Mozilla/5.0", "Accept": "application/json", "Accept-Language": "zh-CN",
		"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Dest": "empty", "Sec-CH-UA-Mobile": "?0",
	}
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.RequestURI() != "/captcha/v1/pow?action=login" {
			t.Errorf("wrong PoW request: %s %s", r.Method, r.URL.RequestURI())
		}
		got, _ := io.ReadAll(r.Body)
		if string(got) != body {
			t.Errorf("browser hints changed: %s", got)
		}
		for name, value := range headers {
			if r.Header.Get(name) != value {
				t.Errorf("browser context %s = %q", name, r.Header.Get(name))
			}
		}
		writeJSON(w, 200, map[string]string{"prefix": "test"})
	}))
	defer upstream.Close()
	s.captcha = &captchaService{url: upstream.URL, client: upstream.Client()}
	req := httptest.NewRequest("POST", "/captcha/v1/pow?action=login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	if rec := request(handler, req); rec.Code != 200 || calls != 1 {
		t.Fatalf("POST PoW proxy = %d, calls = %d", rec.Code, calls)
	}
}

func TestLocalCaptchaProcessAndLifecycle(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node.js is not installed")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	service, err := startLocalCaptcha(Config{Root: root, CaptchaNode: "node"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.close)
	s, handler := securityServer(t)
	s.cfg.CaptchaEnabled = true
	s.captcha = service
	for _, path := range []string{"/login", "/register", "/captcha/assets/captcha.js", "/captcha/assets/captcha.css", "/captcha/assets/pow-worker.js"} {
		rec := request(handler, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || strings.Contains(rec.Body.String(), service.secret) {
			t.Fatalf("public route %s = %d or secret leaked", path, rec.Code)
		}
	}
	pow := request(handler, httptest.NewRequest("GET", "/captcha/v1/pow?action=login", nil))
	var proof struct {
		Bits  int `json:"bits"`
		Agent struct {
			Ticket string `json:"ticket"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(pow.Body.Bytes(), &proof); err != nil || proof.Bits != 20 {
		t.Fatalf("real service PoW configuration: %s", pow.Body.String())
	}
	compatBody, err := json.Marshal(map[string]string{"action": "login", "ticket": proof.Agent.Ticket, "source": "fallback-api"})
	if err != nil {
		t.Fatal(err)
	}
	compatReq := httptest.NewRequest("POST", "/captcha/v1/compat", strings.NewReader(string(compatBody)))
	compatReq.Header.Set("Content-Type", "application/json")
	compat := request(handler, compatReq)
	var detection struct {
		Code string `json:"code"`
		Bot  bool   `json:"bot"`
	}
	if err := json.Unmarshal(compat.Body.Bytes(), &detection); err != nil || compat.Code != http.StatusForbidden || detection.Code != "BOT_DETECTED" || !detection.Bot {
		t.Fatalf("round-bound agent report not forwarded: %d %s", compat.Code, compat.Body.String())
	}
	service.close()
	select {
	case <-service.done:
	case <-time.After(time.Second):
		t.Fatal("child did not exit with stdin EOF")
	}
	if rec := request(handler, httptest.NewRequest("GET", "/captcha/v1/pow?action=login", nil)); rec.Code != 503 {
		t.Fatalf("stopped service: %d", rec.Code)
	}
}

func TestCaptchaEnabledByDefault(t *testing.T) {
	t.Setenv("MIKA_CAPTCHA_ENABLED", "")
	if cfg := Load(t.TempDir()); !cfg.CaptchaEnabled {
		t.Fatal("captcha should be enabled by default")
	}
	t.Setenv("MIKA_CAPTCHA_ENABLED", "false")
	if cfg := Load(t.TempDir()); cfg.CaptchaEnabled {
		t.Fatal("explicit isolated-test opt out ignored")
	}
}
