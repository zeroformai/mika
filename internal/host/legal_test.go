package host

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The legal pages must stay readable without a session: they are linked from
// the login/register page before an account exists.
func TestLegalPagesArePublic(t *testing.T) {
	server := &Server{cfg: Config{Host: "127.0.0.1", Port: "8765"}}
	handler := server.routes()

	cases := []struct {
		path     string
		title    string
		contains []string
	}{
		{
			path:  "/terms",
			title: "用户协议",
			contains: []string{
				"用户协议",
				"AI 生成内容与风险提示",
				"/privacy",
				legalContactEmail,
			},
		},
		{
			path:  "/privacy",
			title: "隐私政策",
			contains: []string{
				"隐私政策",
				"我们收集的信息",
				"第三方共享与委托处理",
				"模型训练",
				"models.dev",
				"mika-session",
				legalContactEmail,
			},
		},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.Host = "127.0.0.1:8765"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", tc.path, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s cache-control = %q", tc.path, got)
		}
		body := rec.Body.String()
		if !strings.Contains(body, tc.title) {
			t.Fatalf("%s missing title %q", tc.path, tc.title)
		}
		for _, want := range tc.contains {
			if !strings.Contains(body, want) {
				t.Fatalf("%s missing %q", tc.path, want)
			}
		}
	}
}

// Registration must state the consent before an account is created.
func TestRegisterPageLinksLegalPages(t *testing.T) {
	server := &Server{cfg: Config{Host: "127.0.0.1", Port: "8765"}}
	handler := server.routes()
	req := httptest.NewRequest(http.MethodGet, "/register", nil)
	req.Host = "127.0.0.1:8765"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"auth-consent", `href="/terms"`, `href="/privacy"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("register page missing %q", want)
		}
	}
}

func TestLegalContactEmailConfigured(t *testing.T) {
	if !strings.Contains(legalContactEmail, "@") || !strings.HasSuffix(legalContactEmail, "gravitychat.top") {
		t.Fatalf("unexpected contact email %q", legalContactEmail)
	}
	if legalTerms.Title == "" || legalPrivacy.Title == "" {
		t.Fatal("legal documents are empty")
	}
}
