package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"html/template"
	"io"
	"mime"
	"net/http"
	"net/mail"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookieName  = "mika-session"
	sessionCookieTTL   = 30 * 24 * time.Hour
	minPasswordRunes   = 8
	maxPasswordBytes   = 72
	maxCredentialBytes = 8 << 10
)

var (
	errUnauthenticated    = errors.New("unauthenticated")
	errSessionUnavailable = errors.New("session unavailable")
	errEmailTaken         = errors.New("email taken")
)

// SessionUser is the signed-in local account.
type SessionUser struct {
	ID                        string
	SuperMika                 bool
	Email                     string
	Username                  string
	FirstName                 string
	LastName                  string
	PasswordUpgradeRequired   bool
	EmailVerified             bool
	LoginEmailVerification    bool
	EmailVerificationRequired bool
}

func (u SessionUser) emailVerificationComplete() bool {
	return u.EmailVerified && !u.EmailVerificationRequired
}

type userContextKey struct{}

func withUser(ctx context.Context, user SessionUser) context.Context {
	return context.WithValue(ctx, userContextKey{}, user)
}

func currentUser(r *http.Request) (SessionUser, bool) {
	user, ok := r.Context().Value(userContextKey{}).(SessionUser)
	return user, ok && user.ID != ""
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if user, err := s.readSession(r); err == nil && user.ID != "" {
		http.Redirect(w, r, authDestination(user.emailVerificationComplete()), http.StatusFound)
		return
	}
	s.renderAuth(w, http.StatusOK, "login", "", "")
}

func (s *Server) loginPost(w http.ResponseWriter, r *http.Request) {
	email, password, ok := s.readCredentials(w, r, "login")
	if !ok {
		return
	}
	release, ok := s.beginAuth(w, r, email)
	if !ok {
		return
	}
	defer release()
	if !s.verifyCaptcha(w, r, "login", email) {
		return
	}
	user, hash, err := s.store.UserByEmail(email)
	if err != nil && !errors.Is(err, ErrNotFound) {
		writeAuthMessage(w, http.StatusServiceUnavailable, "登录暂时不可用")
		return
	}
	// Always perform a bcrypt comparison, including for unknown and legacy users.
	if !passwordMatches(hash, password) {
		s.renderAuth(w, http.StatusUnauthorized, "login", email, "邮箱或密码不正确")
		return
	}
	verificationRequired := user.LoginEmailVerification || user.EmailVerifiedAt == ""
	if err := s.startSessionWithVerification(w, r, user.ID, passwordProblem(password) != "", verificationRequired); err != nil {
		writeAuthMessage(w, http.StatusInternalServerError, "登录暂时不可用")
		return
	}
	http.SetCookie(w, s.authCookie(r, emailChallengeCookie, "", -time.Second))
	http.Redirect(w, r, authDestination(!verificationRequired), http.StatusSeeOther)
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if user, err := s.readSession(r); err == nil && user.ID != "" {
		http.Redirect(w, r, authDestination(user.emailVerificationComplete()), http.StatusFound)
		return
	}
	s.renderAuth(w, http.StatusOK, "register", "", "")
}

func (s *Server) registerPost(w http.ResponseWriter, r *http.Request) {
	email, password, ok := s.readCredentials(w, r, "register")
	if !ok {
		return
	}
	if message := passwordProblem(password); message != "" {
		s.renderAuth(w, http.StatusBadRequest, "register", email, message)
		return
	}
	if len(r.PostForm["confirm_password"]) != 1 || r.URL.Query().Has("confirm_password") || r.PostForm.Get("confirm_password") == "" {
		s.renderAuth(w, http.StatusBadRequest, "register", email, "请在表单中填写确认密码")
		return
	}
	if r.PostForm.Get("confirm_password") != password {
		s.renderAuth(w, http.StatusBadRequest, "register", email, "两次输入的密码不一致")
		return
	}
	release, ok := s.beginAuth(w, r, email)
	if !ok {
		return
	}
	defer release()
	if !s.verifyCaptcha(w, r, "register", email) {
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		writeAuthMessage(w, http.StatusInternalServerError, "注册暂时不可用")
		return
	}
	s.beginEmailRegistration(w, r, email, string(hash))
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if cookie, err := r.Cookie(sessionCookieName); err == nil && cookie.Value != "" {
		if err := s.store.DeleteSession(sessionKey(cookie.Value)); err != nil {
			writeAuthMessage(w, http.StatusServiceUnavailable, "登出暂时不可用，请重试")
			return
		}
	}
	http.SetCookie(w, s.authCookie(r, sessionCookieName, "", -time.Second))
	http.SetCookie(w, s.authCookie(r, emailChallengeCookie, "", -time.Second))
	if s.casdoor != nil {
		s.setCasdoorCookie(w, r, "", -time.Second)
		s.casdoor.finishLogout(w)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	user, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "需要登录"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":                        user.ID,
		"supermika":                 user.SuperMika,
		"email":                     user.Email,
		"email_verified":            user.EmailVerified,
		"login_email_verification":  user.LoginEmailVerification,
		"username":                  user.Username,
		"first_name":                user.FirstName,
		"last_name":                 user.LastName,
		"password_upgrade_required": user.PasswordUpgradeRequired,
		"ultra_only":                s.cfg.UltraOnly,
		"lite_disabled":             s.cfg.LiteDisabled || s.cfg.UltraOnly,
		"casdoor_account_url":       s.casdoor.accountURL(),
	})
}

func (s *Server) dismissPasswordReminder(w http.ResponseWriter, r *http.Request) {
	if _, ok := currentUser(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "需要登录"})
		return
	}
	// Older open tabs still call this endpoint when skipping. A skip only
	// closes that prompt; password eligibility remains until a password change.
	writeJSON(w, http.StatusOK, map[string]bool{"dismissed": true})
}

func (s *Server) updateProfile(w http.ResponseWriter, r *http.Request) {
	user, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "需要登录"})
		return
	}
	var body struct {
		Username string `json:"username"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
		return
	}
	if message := usernameUpdateProblem(body.Username, user.Username); message != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": message})
		return
	}
	username := strings.Trim(body.Username, " ")
	if err := s.store.UpdateUsername(user.ID, body.Username); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "用户名保存失败，请重试"})
		return
	}
	if body.Username != user.Username {
		user.Username = username
	}
	s.me(w, r.WithContext(withUser(r.Context(), user)))
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	user, ok := currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "需要登录"})
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "请求格式不正确"})
		return
	}
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
		ConfirmPassword string `json:"confirm_password"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCredentialBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式不正确"})
		return
	}
	if body.CurrentPassword == "" || len(body.CurrentPassword) > maxPasswordBytes || !utf8.ValidString(body.CurrentPassword) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请填写有效的原密码"})
		return
	}
	if message := passwordProblem(body.NewPassword); message != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": message})
		return
	}
	if body.NewPassword != body.ConfirmPassword {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "两次输入的新密码不一致"})
		return
	}
	// Share the existing account/IP limits and bcrypt concurrency budget. Return
	// JSON here so the settings dialog can show a retry message in place.
	release, retry := s.authLimits.acquire(authClientIP(r), user.Email, time.Now())
	if retry > 0 {
		seconds := int64((retry + time.Second - 1) / time.Second)
		w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "请求过于频繁，请稍后重试"})
		return
	}
	defer release()
	_, oldHash, err := s.store.UserByEmail(user.Email)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "密码修改暂时不可用，请稍后重试"})
		return
	}
	// Existing passwords are verified against their hash without applying the
	// new creation policy, including passwords with no letters or no digits.
	if !passwordMatches(oldHash, body.CurrentPassword) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "原密码不正确"})
		return
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(body.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "密码修改失败，请重试"})
		return
	}
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "需要登录"})
		return
	}
	if err := s.store.ChangePassword(user.ID, oldHash, string(newHash), sessionKey(cookie.Value)); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "账号状态已变化，请刷新后重试"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "密码修改失败，请重试"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "密码已修改，其他设备需重新登录"})
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, filepath.Join(s.cfg.StaticDir, "index.html"))
}

func (s *Server) requireAPI(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		user, err := s.readSession(r)
		if errors.Is(err, errSessionUnavailable) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "登录状态暂时无法确认"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "需要登录"})
			return
		}
		if !user.emailVerificationComplete() {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "请先验证邮箱", "code": "email_verification_required", "redirect": "/verify-email"})
			return
		}
		next(w, r.WithContext(withUser(r.Context(), user)))
	}
}

func (s *Server) requirePage(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		user, err := s.readSession(r)
		if errors.Is(err, errSessionUnavailable) {
			writeAuthMessage(w, http.StatusServiceUnavailable, "登录状态暂时无法确认")
			return
		}
		if err != nil {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		if !user.emailVerificationComplete() {
			http.Redirect(w, r, "/verify-email", http.StatusFound)
			return
		}
		next(w, r.WithContext(withUser(r.Context(), user)))
	}
}

func (s *Server) readSession(r *http.Request) (SessionUser, error) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || len(cookie.Value) != 64 {
		return SessionUser{}, errUnauthenticated
	}
	if _, err := hex.DecodeString(cookie.Value); err != nil {
		return SessionUser{}, errUnauthenticated
	}
	issuer := ""
	if s.casdoor != nil {
		issuer = s.casdoor.issuer
	}
	user, err := s.store.userBySessionIssuer(sessionKey(cookie.Value), issuer)
	if errors.Is(err, ErrNotFound) {
		return SessionUser{}, errUnauthenticated
	}
	if err != nil {
		return SessionUser{}, errSessionUnavailable
	}
	return SessionUser{
		ID:                        user.ID,
		SuperMika:                 user.SuperMika,
		Email:                     user.Email,
		Username:                  user.Username,
		FirstName:                 user.FirstName,
		LastName:                  user.LastName,
		PasswordUpgradeRequired:   user.PasswordUpgradeRequired,
		EmailVerified:             user.EmailVerifiedAt != "",
		LoginEmailVerification:    user.LoginEmailVerification,
		EmailVerificationRequired: user.EmailVerificationRequired,
	}, nil
}

// A long-lived event stream must stop after its session expires or is revoked,
// rather than keeping the authorization from the initial request indefinitely.
func (s *Server) monitorStreamSession(r *http.Request, checks <-chan time.Time, cancel context.CancelFunc) {
	for {
		select {
		case <-r.Context().Done():
			return
		case <-checks:
			if user, err := s.readSession(r); err != nil || !user.emailVerificationComplete() {
				cancel()
				return
			}
		}
	}
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, userID string) error {
	return s.startSessionWithPasswordStatus(w, r, userID, false)
}

func (s *Server) startSessionWithPasswordStatus(w http.ResponseWriter, r *http.Request, userID string, upgradeRequired bool) error {
	return s.startSessionWithVerification(w, r, userID, upgradeRequired, false)
}

func (s *Server) startSessionWithVerification(w http.ResponseWriter, r *http.Request, userID string, upgradeRequired, verificationRequired bool) error {
	return s.startSessionForIssuer(w, r, userID, "", upgradeRequired, verificationRequired)
}

func (s *Server) startSessionForIssuer(w http.ResponseWriter, r *http.Request, userID, issuer string, upgradeRequired, verificationRequired bool) error {
	token, err := randomHex(32)
	if err != nil {
		return err
	}
	expires := time.Now().UTC().Add(sessionCookieTTL)
	previousHash := ""
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		previousHash = sessionKey(cookie.Value)
	}
	if err := s.store.replaceSessionForIssuer(userID, sessionKey(token), previousHash, expires, issuer, upgradeRequired, verificationRequired); err != nil {
		return err
	}
	http.SetCookie(w, s.authCookie(r, sessionCookieName, token, sessionCookieTTL))
	return nil
}

func (s *Server) readCredentials(w http.ResponseWriter, r *http.Request, mode string) (string, string, bool) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" {
		s.renderAuth(w, http.StatusUnsupportedMediaType, mode, "", "请求格式不正确")
		return "", "", false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCredentialBytes)
	if err := r.ParseForm(); err != nil {
		status := http.StatusBadRequest
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		s.renderAuth(w, status, mode, "", "请求格式不正确")
		return "", "", false
	}
	if len(r.PostForm["email"]) != 1 || len(r.PostForm["password"]) != 1 || r.URL.Query().Has("email") || r.URL.Query().Has("password") {
		s.renderAuth(w, http.StatusBadRequest, mode, "", "请在表单中填写邮箱和密码")
		return "", "", false
	}
	email := normalizeEmail(r.PostForm.Get("email"))
	password := r.PostForm.Get("password")
	if !validEmail(email) {
		s.renderAuth(w, http.StatusBadRequest, mode, email, "邮箱格式不正确")
		return "", "", false
	}
	if password == "" {
		s.renderAuth(w, http.StatusBadRequest, mode, email, "请填写密码")
		return "", "", false
	}
	if len(password) > maxPasswordBytes || !utf8.ValidString(password) {
		s.renderAuth(w, http.StatusBadRequest, mode, email, "密码格式不正确或太长")
		return "", "", false
	}
	return email, password, true
}

func (s *Server) authCookie(r *http.Request, name, value string, ttl time.Duration) *http.Cookie {
	cookie := &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || strings.HasPrefix(s.cfg.PublicOrigin, "https://") || (s.cfg.PublicOrigin == "" && secureCookie(s.cfg.Host)),
	}
	if ttl < 0 {
		cookie.MaxAge = -1
		cookie.Expires = time.Unix(1, 0).UTC()
	} else {
		cookie.MaxAge = int(ttl.Seconds())
		cookie.Expires = time.Now().UTC().Add(ttl)
	}
	return cookie
}

func (s *Server) renderAuth(w http.ResponseWriter, code int, mode, email, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = authPage.Execute(w, authView{Mode: mode, Email: email, Error: message, Captcha: s.cfg.CaptchaEnabled})
}

func writeAuthMessage(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(`<!DOCTYPE html><html lang="zh-CN"><meta charset="utf-8"><title>Mika</title><body><p>` + html.EscapeString(message) + `</p><p><a href="/login">重新登录</a></p></body></html>`))
}

func sessionKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validEmail(email string) bool {
	if len(email) < 3 || len(email) > 254 || !utf8.ValidString(email) || strings.ContainsAny(email, " \t\r\n") {
		return false
	}
	address, err := mail.ParseAddress(email)
	return err == nil && address.Address == email && strings.Count(email, "@") == 1
}

func passwordProblem(password string) string {
	if !utf8.ValidString(password) {
		return "密码格式不正确"
	}
	if utf8.RuneCountInString(password) < minPasswordRunes {
		return "密码至少要 8 位"
	}
	if len(password) > maxPasswordBytes {
		return "密码太长"
	}
	hasLetter, hasDigit := false, false
	for _, char := range password {
		hasLetter = hasLetter || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z'
		hasDigit = hasDigit || char >= '0' && char <= '9'
	}
	if !hasLetter || !hasDigit {
		return "密码需同时包含英文字母和数字"
	}
	return ""
}

// A valid cost-10 bcrypt hash, used only to equalize missing-account work.
const dummyPasswordHash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

func passwordMatches(hash, password string) bool {
	if hash == "" || len(password) > maxPasswordBytes {
		_ = bcrypt.CompareHashAndPassword([]byte(dummyPasswordHash), []byte(password))
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

type authView struct {
	Mode    string
	Email   string
	Error   string
	Captcha bool
}

var authPage = template.Must(template.New("auth").Parse(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="color-scheme" content="light">
  <title>Mika</title>
  <link rel="icon" type="image/svg+xml" href="/favicon.svg?v=2">
  <link rel="icon" type="image/png" sizes="32x32" href="/favicon-32.png">
  <link rel="icon" type="image/png" sizes="16x16" href="/favicon-16.png">
  <link rel="apple-touch-icon" href="/apple-touch-icon.png">
  <link rel="stylesheet" href="/style.css?v=9">
  {{if .Captcha}}
  <script defer src="/captcha/assets/captcha.js"></script>
  {{end}}
  <script defer src="/auth.js?v=2"></script>
</head>
<body class="auth">
  <main class="auth-card">
    <img class="auth-logo" src="/logo.svg?v=2" alt="Mika" width="217" height="54">
    {{if eq .Mode "register"}}
    <h1 class="visually-hidden">注册</h1>
    {{else}}
    <h1 class="visually-hidden">登录</h1>
    {{end}}
    {{if .Error}}<p class="auth-error" role="alert">{{.Error}}</p>{{end}}
    <form method="post" action="{{if eq .Mode "register"}}/register{{else}}/login{{end}}">
      <label class="visually-hidden" for="email">电子邮箱</label>
      <input id="email" name="email" type="email" placeholder="电子邮箱" autocomplete="username" autocapitalize="none" spellcheck="false" required value="{{.Email}}">
      <label class="visually-hidden" for="password">密码</label>
      <input id="password" name="password" type="password" placeholder="密码" required autocomplete="{{if eq .Mode "register"}}new-password{{else}}current-password{{end}}" {{if eq .Mode "register"}}aria-describedby="password-requirements"{{end}}>
      {{if eq .Mode "register"}}
      <ul id="password-requirements" class="auth-password-requirements" aria-live="polite">
        <li id="password-length"><span class="visually-hidden">未满足：</span>密码位数≥8位</li>
        <li id="password-composition"><span class="visually-hidden">未满足：</span>包含英文字母、数字</li>
      </ul>
      <label class="visually-hidden" for="confirm-password">确认密码</label>
      <input id="confirm-password" name="confirm_password" type="password" placeholder="确认密码" required autocomplete="new-password" aria-describedby="password-confirm-error">
      <p id="password-confirm-error" class="auth-error auth-password-error" role="alert" hidden>两次输入的密码不一致</p>
      {{end}}
      {{if .Captcha}}
      <div id="auth-captcha" data-action="{{.Mode}}" aria-label="安全验证"></div>
      <input type="hidden" name="captcha_token" id="captcha-token">
      <p id="auth-captcha-error" class="auth-error" role="alert" hidden></p>
      <noscript><p class="auth-error">请启用 JavaScript 以完成安全验证。</p></noscript>
      {{end}}
      <button class="btn btn-primary auth-submit" type="submit" {{if .Captcha}}disabled{{end}}>
        <span>{{if eq .Mode "register"}}发送邮箱验证码{{else}}登录{{end}}</span>
        <svg class="auth-submit-icon" width="24" height="32" viewBox="0 0 24 32" fill="none" aria-hidden="true">
          <rect x="4" y="2" width="16" height="28" rx="4" stroke="currentColor" stroke-width="2"/>
          <path d="M5 24h14" stroke="currentColor" stroke-width="2"/>
          <circle cx="12" cy="27" r="1" fill="currentColor"/>
        </svg>
      </button>
    </form>
    <p class="auth-consent">注册或登录后则代表您已阅读并同意<br>
      <a href="/terms">Mika 用户协议</a> 与 <a href="/privacy">隐私政策</a>
    </p>
    {{if eq .Mode "register"}}
    <p class="auth-switch">已有账号？<a href="/login">登录</a></p>
    {{else}}
    <p class="auth-switch">没有账号？<a href="/register">注册</a></p>
    {{end}}
  </main>
</body>
</html>
`))
