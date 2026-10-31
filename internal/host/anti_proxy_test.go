package host

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testProxySecret = "test-gateway-secret-0123456789abcdef"

func TestGatewayProtectsAllBrowserRoutes(t *testing.T) {
	s, handler := securityServer(t)
	s.cfg.PublicOrigin = "https://mika.example"
	s.cfg.ProxySecret = testProxySecret
	for _, path := range []string{
		"/", "/login", "/register", "/terms", "/privacy", "/app.js",
		"/api/me", "/api/tasks", "/api/tasks/abcd1234/events", "/api/tasks/abcd1234/file",
		"/captcha/v1/pow", "/captcha/assets/captcha.js", "/llm/v1/context",
	} {
		for _, secret := range []string{"", "wrong", testProxySecret + "x"} {
			req := httptest.NewRequest(http.MethodGet, "http://mika.example"+path, nil)
			req.Header.Set(proxySecretHeader, secret)
			req.Header.Set("X-Forwarded-Host", "mika.example")
			req.Header.Set("X-Forwarded-Proto", "https")
			rec := request(handler, req)
			if rec.Code != http.StatusForbidden || rec.Header().Get("Cache-Control") != "no-store" || cookieNamed(rec, sessionCookieName) != nil {
				t.Fatalf("gateway bypass for %s: status=%d headers=%v", path, rec.Code, rec.Header())
			}
			if strings.Contains(rec.Body.String(), testProxySecret) {
				t.Fatal("gateway secret leaked")
			}
		}
	}
	// A gateway credential grants ingress only, not a user session.
	for path, want := range map[string]int{"/login": http.StatusOK, "/terms": http.StatusOK, "/api/me": http.StatusUnauthorized} {
		req := httptest.NewRequest(http.MethodGet, "http://mika.example"+path, nil)
		req.Header.Set(proxySecretHeader, testProxySecret)
		if rec := request(handler, req); rec.Code != want {
			t.Fatalf("trusted ingress %s: got %d, want %d", path, rec.Code, want)
		}
	}
	for _, values := range [][]string{{testProxySecret, testProxySecret}, {testProxySecret, "wrong"}, {"wrong", testProxySecret}} {
		req := httptest.NewRequest(http.MethodGet, "http://mika.example/login", nil)
		req.Header[proxySecretHeader] = values
		if rec := request(handler, req); rec.Code != http.StatusForbidden {
			t.Fatal("ambiguous gateway credential accepted")
		}
	}
}

func TestGatewayCredentialDoesNotReachHandlers(t *testing.T) {
	s := &Server{cfg: Config{PublicOrigin: "https://mika.example", ProxySecret: testProxySecret}}
	called := false
	handler := s.protectBrowser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if r.Header.Get(proxySecretHeader) != "" {
			t.Error("gateway credential reached downstream handler")
		}
	}))
	req := httptest.NewRequest(http.MethodGet, "http://mika.example/login", nil)
	req.Header.Set(proxySecretHeader, testProxySecret)
	if rec := request(handler, req); rec.Code != http.StatusOK || !called {
		t.Fatalf("trusted request rejected: %d", rec.Code)
	}
}

func TestMirroredReadsAreRejected(t *testing.T) {
	s, handler := securityServer(t)
	s.cfg.PublicOrigin = "https://mika.example"
	user := securityAccount(t, s, "reader@example.com", "valid-password")
	cookie := securitySession(t, s, user)
	for _, values := range []map[string]string{
		{"Origin": "https://mirror.example"},
		{"Origin": "null"},
		{"Origin": "http://mika.example"},
		{"Origin": "https://mika.example:444"},
		{"Referer": "https://mirror.example/tasks"},
		{"Referer": "https://user@mika.example/tasks"},
		{"Sec-Fetch-Site": "cross-site"},
		{"Sec-Fetch-Site": "same-site"},
		{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "iframe"},
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodOptions} {
			for _, path := range []string{"/api/me", "/api/tasks", "/api/tasks/abcd1234/events", "/captcha/v1/pow", "/app.js"} {
				req := httptest.NewRequest(method, "http://mika.example"+path, nil)
				req.AddCookie(cookie)
				for name, value := range values {
					req.Header.Set(name, value)
				}
				if rec := request(handler, req); rec.Code != http.StatusForbidden {
					t.Fatalf("mirrored %s %s (%v) accepted: %d", method, path, values, rec.Code)
				}
			}
		}
	}
	for _, name := range []string{"Origin", "Referer"} {
		for _, values := range [][]string{{"", "https://mirror.example"}, {"https://mika.example", "https://mirror.example"}, {""}} {
			req := httptest.NewRequest(http.MethodGet, "http://mika.example/api/me", nil)
			req.AddCookie(cookie)
			req.Header[name] = values
			if rec := request(handler, req); rec.Code != http.StatusForbidden {
				t.Fatalf("ambiguous %s accepted: %d", name, rec.Code)
			}
		}
	}
	for _, values := range []map[string]string{
		{},
		{"Origin": "https://mika.example", "Referer": "https://mika.example/tasks", "Sec-Fetch-Site": "same-origin"},
		{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document", "Referer": "https://search.example/results"},
	} {
		req := httptest.NewRequest(http.MethodGet, "http://mika.example/api/me", nil)
		req.AddCookie(cookie)
		for name, value := range values {
			req.Header.Set(name, value)
		}
		if rec := request(handler, req); rec.Code != http.StatusOK {
			t.Fatalf("legitimate read (%v) rejected: %d", values, rec.Code)
		}
	}
	// Even a valid gateway credential must not bypass the public Host pin.
	s.cfg.ProxySecret = testProxySecret
	req := httptest.NewRequest(http.MethodGet, "http://mirror.example/api/me", nil)
	req.AddCookie(cookie)
	req.Header.Set(proxySecretHeader, testProxySecret)
	req.Header.Set("X-Forwarded-Host", "mika.example")
	if rec := request(handler, req); rec.Code != http.StatusForbidden {
		t.Fatal("gateway credential bypassed Host pin")
	}
}

func TestPublicCSPPinsResourcesAndForms(t *testing.T) {
	s, handler := securityServer(t)
	s.cfg.PublicOrigin = "https://mika.example:8443"
	rec := request(handler, httptest.NewRequest(http.MethodGet, "http://mika.example:8443/login", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d", rec.Code)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, directive := range []string{"default-src", "script-src", "connect-src", "style-src", "img-src", "form-action"} {
		if !strings.Contains(csp, directive+" https://mika.example:8443") {
			t.Fatalf("CSP does not pin %s: %s", directive, csp)
		}
	}
	if strings.Contains(csp, "'self'") || rec.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" || rec.Header().Get("Cross-Origin-Opener-Policy") != "same-origin" {
		t.Fatalf("missing mirror resource protections: %v", rec.Header())
	}
}

func TestProxySecurityConfigurationFailsBeforeStartup(t *testing.T) {
	for _, cfg := range []Config{
		{ProxySecret: testProxySecret},
		{PublicOrigin: "http://mika.example"},
		{PublicOrigin: "https://mika.example", ProxySecret: "short"},
		{PublicOrigin: "https://mika.example", ProxySecret: strings.Repeat("x", 257)},
		{PublicOrigin: "https://mika.example", ProxySecret: testProxySecret + "\n"},
		{PublicOrigin: "https://mika.example", ProxySecret: " " + testProxySecret},
		{PublicOrigin: "https://mika.example", ProxySecret: testProxySecret + "中文"},
		{PublicOrigin: "https://*.example"},
		{PublicOrigin: "https://mika.example;script-src"},
		{PublicOrigin: "https://[mika.example]"},
		{PublicOrigin: "https://::1"},
		{PublicOrigin: "https://mika.example/path"},
	} {
		if _, err := New(cfg); err == nil || !strings.Contains(err.Error(), "MIKA_") || strings.Contains(err.Error(), testProxySecret) {
			t.Fatalf("unsafe security configuration did not fail safely: %v", err)
		}
	}
	for _, cfg := range []Config{
		{}, {PublicOrigin: "http://localhost:8765"},
		{PublicOrigin: "https://mika.example:8443", ProxySecret: testProxySecret},
	} {
		if err := validateBrowserSecurity(cfg); err != nil {
			t.Fatalf("valid security configuration rejected: %v", err)
		}
	}
	t.Setenv("MIKA_PUBLIC_ORIGIN", "https://mika.example")
	t.Setenv("MIKA_PROXY_SECRET", testProxySecret)
	if cfg := Load(t.TempDir()); cfg.ProxySecret != testProxySecret || cfg.PublicOrigin != "https://mika.example" {
		t.Fatal("gateway configuration was not loaded")
	}
}
