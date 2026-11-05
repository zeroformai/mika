package host

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestEmailSendRequiresFreshPurposeAndIPBoundCaptcha(t *testing.T) {
	for _, purpose := range []string{"register", "verify"} {
		t.Run(purpose, func(t *testing.T) {
			s, handler := securityServer(t)
			m := s.mail.(*captureMailer)
			var cookies []*http.Cookie
			if purpose == "register" {
				initial := postForm(handler, "/register", url.Values{"email": {"new@example.com"}, "password": {"Newpass123"}, "confirm_password": {"Newpass123"}})
				if initial.Code != 303 {
					t.Fatalf("initial registration = %d", initial.Code)
				}
				cookies = []*http.Cookie{cookieNamed(initial, emailChallengeCookie)}
			} else {
				cookies = []*http.Cookie{securitySession(t, s, unverifiedAccount(t, s, "legacy@example.com"))}
			}
			originalMessages := len(m.messages)
			if _, err := s.store.db.Exec(`DELETE FROM email_send_limits`); err != nil {
				t.Fatal(err)
			}
			s.cfg.CaptchaEnabled = true
			calls := 0
			used := map[string]bool{}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/captcha/v1/siteverify" || r.Header.Get("Authorization") != "Bearer email-private-secret" {
					t.Error("incorrect private captcha request")
				}
				var input map[string]string
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
				}
				if input["action"] != "email-send" || input["ip"] != "192.0.2.1" {
					t.Errorf("wrong email binding: %v", input)
				}
				// b belongs to register/login; c belongs to a different IP.
				token := input["token"]
				valid := (token == strings.Repeat("a", 64) || token == strings.Repeat("d", 64) || token == strings.Repeat("e", 64)) && !used[token]
				if valid {
					used[token] = true
				}
				writeJSON(w, 200, map[string]bool{"success": valid})
			}))
			defer upstream.Close()
			s.captcha = &captchaService{url: upstream.URL, secret: "email-private-secret", client: upstream.Client()}
			for _, tokens := range [][]string{nil, {""}, {"invalid"}, {strings.Repeat("a", 64), strings.Repeat("d", 64)}} {
				result := emailForm(handler, "/verify-email/send", url.Values{"captcha_token": tokens}, cookies...)
				if result.Code != 400 || len(m.messages) != originalMessages {
					t.Fatalf("invalid captcha sent email: %d", result.Code)
				}
			}
			query := emailForm(handler, "/verify-email/send?captcha_token=leaked", url.Values{"captcha_token": {strings.Repeat("a", 64)}}, cookies...)
			if query.Code != 400 || calls != 0 {
				t.Fatal("ambiguous token reached private verifier")
			}
			for _, token := range []string{strings.Repeat("b", 64), strings.Repeat("c", 64)} {
				if result := emailForm(handler, "/verify-email/send", url.Values{"captcha_token": {token}}, cookies...); result.Code != 400 || len(m.messages) != originalMessages {
					t.Fatal("wrong-purpose or wrong-IP token sent email")
				}
			}
			var limits int
			if err := s.store.db.QueryRow(`SELECT count(*) FROM email_send_limits`).Scan(&limits); err != nil || limits != 0 {
				t.Fatal("failed captcha consumed email quota")
			}
			page := authed(handler, "GET", "/verify-email", nil, cookies[0])
			if !strings.Contains(page.Body.String(), `data-captcha-enabled="true"`) || !strings.Contains(page.Body.String(), `id="message-captcha-dialog"`) {
				t.Fatal("email page has no captcha flow")
			}
			accepted := emailForm(handler, "/verify-email/send", url.Values{"captcha_token": {strings.Repeat("a", 64)}}, cookies...)
			if accepted.Code != 303 || len(m.messages) != originalMessages+1 {
				t.Fatalf("fresh captcha did not send: %d %s", accepted.Code, accepted.Body.String())
			}
			if purpose == "verify" {
				cookies = append(cookies, cookieNamed(accepted, emailChallengeCookie))
			}
			limited := emailForm(handler, "/verify-email/send", url.Values{"captcha_token": {strings.Repeat("d", 64)}}, cookies...)
			if limited.Code != 429 || len(m.messages) != originalMessages+1 {
				t.Fatal("fresh captcha bypassed email cooldown")
			}
			// Clear only this test's cooldown so replay cannot hide behind a 429.
			if _, err := s.store.db.Exec(`DELETE FROM email_send_limits`); err != nil {
				t.Fatal(err)
			}
			replay := emailForm(handler, "/verify-email/send", url.Values{"captcha_token": {strings.Repeat("a", 64)}}, cookies...)
			if replay.Code != 400 || len(m.messages) != originalMessages+1 {
				t.Fatal("captcha replay sent email")
			}
			if retry := emailForm(handler, "/verify-email/send", url.Values{"captcha_token": {strings.Repeat("d", 64)}}, cookies...); retry.Code != 400 {
				t.Fatal("rate-limited request retained a reusable captcha")
			}
			second := emailForm(handler, "/verify-email/send", url.Values{"captcha_token": {strings.Repeat("e", 64)}}, cookies...)
			if second.Code != 303 || len(m.messages) != originalMessages+2 {
				t.Fatal("second fresh captcha rejected")
			}
		})
	}
}

func TestEmailSendCaptchaFailsClosed(t *testing.T) {
	for _, mode := range []string{"missing", "rejected", "malformed", "server-error"} {
		t.Run(mode, func(t *testing.T) {
			s, handler := securityServer(t)
			u := unverifiedAccount(t, s, "legacy@example.com")
			cookie := securitySession(t, s, u)
			s.cfg.CaptchaEnabled = true
			if mode != "missing" {
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if mode == "server-error" {
						w.WriteHeader(503)
					}
					body := `{"success":false}`
					if mode == "malformed" {
						body = `{"success":"true"}`
					}
					_, _ = w.Write([]byte(body))
				}))
				defer upstream.Close()
				s.captcha = &captchaService{url: upstream.URL, secret: "email-private-secret", client: upstream.Client()}
			}
			result := emailForm(handler, "/verify-email/send", url.Values{"captcha_token": {strings.Repeat("a", 64)}}, cookie)
			want := 503
			if mode == "rejected" {
				want = 400
			}
			if result.Code != want || len(s.mail.(*captureMailer).messages) != 0 || strings.Contains(result.Body.String(), "email-private-secret") {
				t.Fatalf("captcha failure unsafe: %d", result.Code)
			}
			var pending int
			if err := s.store.db.QueryRow(`SELECT count(*) FROM email_challenges`).Scan(&pending); err != nil || pending != 0 {
				t.Fatal("failed captcha created pending email challenge")
			}
		})
	}
}
