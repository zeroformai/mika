package host

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"math/big"
	"mime"
	"net/http"
	"strconv"
	"time"

	"mika/internal/mailer"
)

const emailChallengeCookie = "mika-email-challenge"

type emailSender interface {
	SendHTML(context.Context, string, string, string, string, ...mailer.InlineImage) error
}

func authDestination(verified bool) string {
	if !verified {
		return "/verify-email"
	}
	return "/"
}

func (s *Server) beginEmailRegistration(w http.ResponseWriter, r *http.Request, email, passwordHash string) {
	if _, _, err := s.store.UserByEmail(email); err == nil {
		s.renderAuth(w, http.StatusConflict, "register", email, "这个邮箱已经注册")
		return
	} else if !errors.Is(err, ErrNotFound) {
		s.renderAuth(w, http.StatusServiceUnavailable, "register", email, "注册暂时不可用")
		return
	}
	if s.mail == nil {
		s.renderAuth(w, http.StatusServiceUnavailable, "register", email, "邮件服务暂时不可用，请稍后重试")
		return
	}
	token, err := randomHex(32)
	if err != nil {
		writeAuthMessage(w, 503, "注册暂时不可用")
		return
	}
	c := emailChallenge{TokenHash: sessionKey(token), Email: email, Purpose: "register", PasswordHash: passwordHash, ExpiresAt: time.Now().Add(emailChallengeTTL).Unix()}
	if err := s.store.createEmailChallenge(c); err != nil {
		writeAuthMessage(w, 503, "注册暂时不可用")
		return
	}
	http.SetCookie(w, s.authCookie(r, emailChallengeCookie, token, emailChallengeTTL))
	s.deliverEmailCode(w, r, token, c)
}

// Unverified sessions are usable only by verification/logout handlers. Every
// existing session is gated using the account's current database status.
func (s *Server) verificationState(w http.ResponseWriter, r *http.Request) (string, emailChallenge, SessionUser, bool) {
	user, err := s.readSession(r)
	if errors.Is(err, errSessionUnavailable) {
		writeAuthMessage(w, 503, "登录状态暂时无法确认")
		return "", emailChallenge{}, user, false
	}
	if err == nil && user.emailVerificationComplete() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return "", emailChallenge{}, user, false
	}
	if cookie, err := r.Cookie(emailChallengeCookie); err == nil && len(cookie.Value) == 64 {
		if _, err := hex.DecodeString(cookie.Value); err == nil {
			c, err := s.store.emailChallenge(cookie.Value)
			if err != nil && !errors.Is(err, ErrNotFound) {
				writeAuthMessage(w, 503, "邮箱验证暂时不可用")
				return "", emailChallenge{}, user, false
			}
			if err == nil {
				if c.Purpose == "register" && user.ID == "" {
					return cookie.Value, c, user, true
				}
				session, _ := r.Cookie(sessionCookieName)
				if c.Purpose == "verify" && user.ID == c.UserID && c.Email == normalizeEmail(user.Email) && session != nil && c.SessionHash == sessionKey(session.Value) {
					c.Login = user.EmailVerified
					return cookie.Value, c, user, true
				}
			}
		}
	}
	if user.ID != "" {
		return "", emailChallenge{Email: normalizeEmail(user.Email), Purpose: "verify", UserID: user.ID, Login: user.EmailVerified}, user, true
	}
	s.renderAuth(w, http.StatusBadRequest, "register", "", "邮箱验证已过期，请重新填写注册信息")
	return "", emailChallenge{}, user, false
}

func (s *Server) verifyEmailPage(w http.ResponseWriter, r *http.Request) {
	_, c, _, ok := s.verificationState(w, r)
	if ok {
		s.renderEmailVerification(w, 200, c, "")
	}
}

func readEmailForm(w http.ResponseWriter, r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" {
		writeAuthMessage(w, 415, "请求格式不正确")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if err := r.ParseForm(); err != nil {
		writeAuthMessage(w, 400, "请求格式不正确")
		return false
	}
	return true
}

func (s *Server) sendVerificationEmail(w http.ResponseWriter, r *http.Request) {
	if !readEmailForm(w, r) {
		return
	}
	token, c, user, ok := s.verificationState(w, r)
	if !ok {
		return
	}
	if s.mail == nil {
		s.renderEmailVerification(w, 503, c, "邮件服务暂时不可用，请稍后重试")
		return
	}
	// Each send from this page requires its own single-use token, separate
	// from login/registration and bound to the connection IP.
	if s.cfg.CaptchaEnabled {
		if len(r.PostForm["captcha_token"]) != 1 || r.URL.Query().Has("captcha_token") {
			s.renderEmailVerification(w, http.StatusBadRequest, c, "请完成安全验证后重新发送")
			return
		}
		status, message := s.consumeCaptcha(r, r.PostForm.Get("captcha_token"), "email-send")
		if status != http.StatusOK {
			s.renderEmailVerification(w, status, c, message)
			return
		}
	}
	if token == "" {
		var err error
		token, err = randomHex(32)
		if err != nil {
			writeAuthMessage(w, 503, "邮箱验证暂时不可用")
			return
		}
		cookie, _ := r.Cookie(sessionCookieName)
		c.TokenHash, c.SessionHash = sessionKey(token), sessionKey(cookie.Value)
		c.UserID = user.ID
		c.ExpiresAt = time.Now().Add(emailChallengeTTL).Unix()
		if err := s.store.createEmailChallenge(c); err != nil {
			writeAuthMessage(w, 503, "邮箱验证暂时不可用")
			return
		}
		http.SetCookie(w, s.authCookie(r, emailChallengeCookie, token, emailChallengeTTL))
	}
	s.deliverEmailCode(w, r, token, c)
}

func (s *Server) deliverEmailCode(w http.ResponseWriter, r *http.Request, token string, c emailChallenge) {
	value, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		s.renderEmailVerification(w, 503, c, "邮箱验证暂时不可用")
		return
	}
	code := fmt.Sprintf("%06d", value.Int64())
	codeHash := sessionKey(token + ":" + code)
	at := time.Now()
	if err := s.store.prepareEmailCode(c, codeHash, authClientIP(r), at); err != nil {
		var limited *emailRateError
		if errors.As(err, &limited) {
			seconds := int64((limited.retry + time.Second - 1) / time.Second)
			w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
			c.SentAt = at.Unix() + seconds - 60
			s.renderEmailVerification(w, 429, c, limited.Error())
		} else {
			s.renderEmailVerification(w, 503, c, "邮箱验证暂时不可用")
		}
		return
	}
	c.SentAt, c.Delivered = at.Unix(), false
	purpose := c.Purpose
	if c.Login {
		purpose = "login"
	}
	body, htmlBody, err := verificationMessage(purpose, code)
	if err != nil {
		s.renderEmailVerification(w, 503, c, "邮箱验证暂时不可用")
		return
	}
	if err := s.mail.SendHTML(r.Context(), c.Email, "Mika 邮箱验证码", body, htmlBody, mailer.InlineImage{CID: "mika-logo", PNG: emailLogoPNG}); err != nil {
		s.renderEmailVerification(w, 503, c, "验证码发送失败，请稍后重新发送")
		return
	}
	if err := s.store.emailDelivered(c.TokenHash, codeHash); err != nil {
		s.renderEmailVerification(w, 503, c, "验证码状态保存失败，请稍后重新发送")
		return
	}
	http.Redirect(w, r, "/verify-email", http.StatusSeeOther)
}

func (s *Server) verifyEmailPost(w http.ResponseWriter, r *http.Request) {
	if !readEmailForm(w, r) {
		return
	}
	token, c, _, ok := s.verificationState(w, r)
	if !ok {
		return
	}
	release, retry := s.authLimits.acquire(authClientIP(r), c.Email, time.Now())
	if retry > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(int64((retry+time.Second-1)/time.Second), 10))
		s.renderEmailVerification(w, 429, c, "请求过于频繁，请稍后重试")
		return
	}
	defer release()
	code := r.PostForm.Get("code")
	valid := token != "" && len(r.PostForm["code"]) == 1 && !r.URL.Query().Has("code") && len(code) == 6
	for _, char := range code {
		valid = valid && char >= '0' && char <= '9'
	}
	if !valid {
		s.renderEmailVerification(w, 400, c, "请填写邮件中的 6 位数字验证码")
		return
	}
	sessionHash := ""
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		sessionHash = sessionKey(cookie.Value)
	}
	user, err := s.store.consumeEmailCode(token, code, sessionHash, time.Now())
	if err != nil {
		if errors.Is(err, errEmailTaken) {
			s.renderAuth(w, 409, "login", c.Email, "这个邮箱已经注册，请登录")
			return
		}
		if errors.Is(err, errEmailCode) || errors.Is(err, errUnauthenticated) {
			s.renderEmailVerification(w, 400, c, errEmailCode.Error())
			return
		}
		s.renderEmailVerification(w, 503, c, "邮箱验证暂时不可用，请稍后重试")
		return
	}
	if c.Purpose == "register" {
		if err := s.startSession(w, r, user.ID); err != nil {
			writeAuthMessage(w, 503, "账号已创建，请重新登录")
			return
		}
	}
	http.SetCookie(w, s.authCookie(r, emailChallengeCookie, "", -time.Second))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) renderEmailVerification(w http.ResponseWriter, status int, c emailChallenge, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = emailVerificationPage.Execute(w, struct {
		Email, Error              string
		Registration, Sent, Login bool
		Captcha                   bool
		RetryAt                   int64
	}{c.Email, message, c.Purpose == "register", c.Delivered, c.Login, s.cfg.CaptchaEnabled, c.SentAt + 60})
}

var emailVerificationPage = template.Must(template.New("email-verification").Parse(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="color-scheme" content="light">
  <title>验证邮箱 · Mika</title>
  <link rel="icon" type="image/svg+xml" href="/favicon.svg?v=2">
  <link rel="stylesheet" href="/style.css?v=8">
  {{if .Captcha}}<script defer src="/message-captcha.js?v=2"></script>{{end}}
  <script defer src="/email-verification.js?v=2"></script>
</head>
<body class="auth">
  <main class="auth-card email-verification">
    <img class="auth-logo" src="/logo.svg?v=2" alt="Mika" width="217" height="54">
    <h1>{{if .Login}}验证登录身份{{else}}验证您的邮箱{{end}}</h1>
    <p class="auth-description" title="{{.Email}}">{{if .Sent}}我们为您的邮箱发送了一封邮件，请输入邮件中的 6 位验证码{{else}}{{if .Login}}请通过邮箱验证身份以完成本次登录{{else}}验证邮箱后即可继续使用{{end}}，请点击下方「发送」获取 6 位验证码{{end}}</p>
    <p id="code-help" class="visually-hidden">验证邮箱：{{.Email}}。验证码 10 分钟内有效，请在当前浏览器中填写。{{if not .Registration}}您的账号和历史任务会保留。{{end}}</p>
    {{if .Error}}<p class="auth-error" role="alert">{{.Error}}</p>{{end}}
    <form method="post" action="/verify-email">
      <label class="visually-hidden" for="email-code">邮箱验证码</label>
      <div class="email-code-field">
        <input id="email-code" name="code" type="text" placeholder="验证码" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9]{6}" minlength="6" maxlength="6" required aria-describedby="code-help">
        <button class="email-resend" form="email-resend" type="submit" data-retry-at="{{.RetryAt}}">{{if .Sent}}重发{{else}}发送{{end}}</button>
      </div>
      <button class="btn btn-primary auth-submit" type="submit"><span>验证</span>
        <svg class="auth-submit-icon" width="24" height="32" viewBox="0 0 24 32" fill="none" aria-hidden="true">
          <rect x="4" y="2" width="16" height="28" rx="4" stroke="currentColor" stroke-width="2"/>
          <path d="M5 24h14" stroke="currentColor" stroke-width="2"/>
          <circle cx="12" cy="27" r="1" fill="currentColor"/>
        </svg>
      </button>
    </form>
    <form id="email-resend" method="post" action="/verify-email/send" data-captcha-enabled="{{.Captcha}}">
      <input type="hidden" name="captcha_token" id="email-captcha-token">
    </form>
    <p id="email-resend-error" class="auth-error" role="alert" hidden></p>
    <span id="email-resend-status" class="visually-hidden" role="status" aria-live="polite"></span>
    <p class="verification-help">没有找到邮件？请查阅垃圾箱</p>
  </main>
  <nav class="verification-navigation" aria-label="账号选项">
    {{if .Registration}}<a href="/register">返回注册</a>{{else}}<form method="post" action="/logout"><button type="submit">退出登录</button></form>{{end}}
  </nav>
  {{if .Captcha}}
  <dialog id="message-captcha-dialog" class="message-captcha-dialog" aria-labelledby="message-captcha-title" aria-describedby="message-captcha-description">
    <h2 id="message-captcha-title">请完成安全验证</h2>
    <p id="message-captcha-description">验证通过后将发送邮箱验证码。</p>
    <div id="message-captcha" aria-label="安全验证"></div>
    <p id="message-captcha-status" role="status">正在加载安全验证…</p>
    <button id="message-captcha-cancel" class="btn btn-secondary" type="button" autofocus>取消发送</button>
  </dialog>
  {{end}}
</body>
</html>`))
