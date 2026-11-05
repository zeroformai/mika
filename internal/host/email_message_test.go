package host

import (
	"strings"
	"testing"
)

func TestVerificationMessageAlternatives(t *testing.T) {
	for _, purpose := range []string{"register", "verify", "login"} {
		text, html, err := verificationMessage(purpose, "012345")
		if err != nil {
			t.Fatal(err)
		}
		for _, body := range []string{text, html} {
			for _, expected := range []string{"012345", "10 分钟", "Mika"} {
				if !strings.Contains(body, expected) {
					t.Fatalf("%s message missing %q", purpose, expected)
				}
			}
		}
		if !strings.Contains(text, "contact@gravitychat.top") || !strings.Contains(html, `src="cid:mika-logo"`) || len(emailLogoPNG) == 0 {
			t.Fatal("missing text contact or inline logo")
		}
		if strings.Contains(html, "https://") || strings.Contains(html, "<script") {
			t.Fatal("verification email loads external resources or scripts")
		}
		if purpose == "register" && !strings.Contains(html, "创建 Mika 账号") {
			t.Fatal("registration purpose missing")
		}
		if purpose == "verify" && !strings.Contains(html, "验证 Mika 账号的邮箱") {
			t.Fatal("legacy verification purpose missing")
		}
	}
	_, escaped, err := verificationMessage("register", `<img src=x onerror=alert(1)>`)
	if err != nil || strings.Contains(escaped, "<img src=x") || !strings.Contains(escaped, "&lt;img src=x") {
		t.Fatal("template failed to escape data")
	}
}
