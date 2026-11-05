package host

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestRegistrationPasswordConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		confirm []string
		query   string
		want    int
	}{
		{"missing", nil, "", http.StatusBadRequest},
		{"empty", []string{""}, "", http.StatusBadRequest},
		{"different", []string{"Otherpass123"}, "", http.StatusBadRequest},
		{"extra whitespace", []string{"Newpass123 "}, "", http.StatusBadRequest},
		{"duplicate", []string{"Newpass123", "Otherpass123"}, "", http.StatusBadRequest},
		{"query only", nil, "?confirm_password=Newpass123", http.StatusBadRequest},
		{"query and body", []string{"Newpass123"}, "?confirm_password=Newpass123", http.StatusBadRequest},
		{"matching", []string{"Newpass123"}, "", http.StatusSeeOther},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, handler := securityServer(t)
			sender := &captureMailer{}
			s.mail = sender
			form := url.Values{"email": {"new@example.com"}, "password": {"Newpass123"}}
			form["confirm_password"] = tc.confirm
			rec := postForm(handler, "/register"+tc.query, form)
			if rec.Code != tc.want || cookieNamed(rec, sessionCookieName) != nil {
				t.Fatalf("registration = %d %s", rec.Code, rec.Body.String())
			}
			if tc.want == http.StatusBadRequest {
				if len(sender.messages) != 0 || cookieNamed(rec, emailChallengeCookie) != nil {
					t.Fatal("invalid confirmation started email verification")
				}
				if !strings.Contains(rec.Body.String(), `value="new@example.com"`) || strings.Contains(rec.Body.String(), `value="Newpass123"`) {
					t.Fatal("error page must retain only the email")
				}
			} else if len(sender.messages) != 1 || rec.Header().Get("Location") != "/verify-email" {
				t.Fatal("matching passwords did not start email verification")
			}
		})
	}
}
