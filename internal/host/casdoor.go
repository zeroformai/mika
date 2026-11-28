package host

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	casdoorCallbackPath = "/auth/casdoor/callback"
	casdoorCookieName   = "mika-casdoor-flow"
	casdoorFlowTTL      = 10 * time.Minute
)

type casdoorConfig struct {
	Issuer, ClientID, ClientSecret, LocalOrigin string
	SuperMikaGroup                              string
}

type casdoorAuth struct {
	issuer         string
	publicOrigin   string
	oauth          oauth2.Config
	verifier       *oidc.IDTokenVerifier
	http           *http.Client
	accountAPI     string
	superMikaGroup string
}

func newCasdoorAuth(cfg casdoorConfig, publicOrigin string) (*casdoorAuth, error) {
	if cfg.Issuer == "" && cfg.ClientID == "" && cfg.ClientSecret == "" && cfg.LocalOrigin == "" {
		return nil, nil
	}
	issuer, err := parseOrigin(cfg.Issuer)
	if err != nil || (issuer.Scheme != "https" && !loopbackHost(issuer.Hostname())) {
		return nil, errors.New("MIKA_CASDOOR_ISSUER 必须是 Casdoor 的 HTTPS 来源地址或本机回环地址")
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" || publicOrigin == "" {
		return nil, errors.New("Casdoor 需要配置 MIKA_CASDOOR_CLIENT_ID、MIKA_CASDOOR_CLIENT_SECRET 和 MIKA_PUBLIC_ORIGIN")
	}
	backend := cfg.Issuer
	if cfg.LocalOrigin != "" {
		local, err := parseOrigin(cfg.LocalOrigin)
		if err != nil || !loopbackHost(local.Hostname()) {
			return nil, errors.New("MIKA_CASDOOR_LOCAL_ORIGIN 必须是本机回环地址")
		}
		backend = cfg.LocalOrigin
	}
	client := &http.Client{
		Timeout:       12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	keys := oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), client), backend+"/.well-known/jwks")
	return &casdoorAuth{
		issuer:         cfg.Issuer,
		publicOrigin:   publicOrigin,
		http:           client,
		accountAPI:     backend + "/api/get-account",
		superMikaGroup: strings.TrimSpace(cfg.SuperMikaGroup),
		verifier:       oidc.NewVerifier(cfg.Issuer, keys, &oidc.Config{ClientID: cfg.ClientID}),
		oauth: oauth2.Config{
			ClientID:     cfg.ClientID,
			ClientSecret: cfg.ClientSecret,
			RedirectURL:  publicOrigin + casdoorCallbackPath,
			Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
			Endpoint: oauth2.Endpoint{
				AuthURL:   cfg.Issuer + "/login/oauth/authorize",
				TokenURL:  backend + "/api/login/oauth/access_token",
				AuthStyle: oauth2.AuthStyleInParams,
			},
		},
	}, nil
}

func (a *casdoorAuth) accountURL() string {
	if a == nil {
		return ""
	}
	return a.issuer + "/account"
}

func (a *casdoorAuth) logoutURL() string {
	query := url.Values{"client_id": {a.oauth.ClientID}, "post_logout_redirect_uri": {a.publicOrigin + "/login"}}
	return a.issuer + "/api/logout?" + query.Encode()
}

var casdoorLogoutPage = template.Must(template.New("casdoor-logout").Parse(`<!doctype html>
<html lang="zh-CN"><meta charset="utf-8"><title>退出登录 · Mika</title>
<meta http-equiv="refresh" content="0;url={{.}}"><p><a href="{{.}}">继续退出登录</a></p></html>`))

func (a *casdoorAuth) finishLogout(w http.ResponseWriter) {
	// Start a new navigation so the sign-out form can stay restricted to Mika's origin.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_ = casdoorLogoutPage.Execute(w, a.logoutURL())
}

func (s *Server) setCasdoorCookie(w http.ResponseWriter, r *http.Request, value string, ttl time.Duration) {
	cookie := s.authCookie(r, casdoorCookieName, value, ttl)
	cookie.Path = casdoorCallbackPath
	http.SetCookie(w, cookie)
}

func (s *Server) casdoorStart(register bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		if _, err := s.readSession(r); err == nil {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		state, err := randomHex(32)
		if err != nil {
			writeAuthMessage(w, http.StatusServiceUnavailable, "暂时无法连接统一登录，请重试")
			return
		}
		browser, err := randomHex(32)
		if err != nil {
			writeAuthMessage(w, http.StatusServiceUnavailable, "暂时无法连接统一登录，请重试")
			return
		}
		verifier := oauth2.GenerateVerifier()
		if err := s.store.saveCasdoorFlow(state, browser, verifier); err != nil {
			writeAuthMessage(w, http.StatusServiceUnavailable, "暂时无法连接统一登录，请重试")
			return
		}
		auth := s.casdoor.oauth
		if register {
			auth.Endpoint.AuthURL = s.casdoor.issuer + "/signup/oauth/authorize"
		}
		s.setCasdoorCookie(w, r, browser, casdoorFlowTTL)
		http.Redirect(w, r, auth.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oidc.Nonce(casdoorNonce(verifier))), http.StatusFound)
	}
}

func casdoorNonce(verifier string) string { return sessionKey("casdoor-nonce:" + verifier) }

type casdoorClaims struct {
	Email         string   `json:"email"`
	EmailVerified bool     `json:"email_verified"`
	FirstName     string   `json:"given_name"`
	LastName      string   `json:"family_name"`
	Groups        []string `json:"groups"`
	SuperMika     bool     `json:"-"`
}

func (a *casdoorAuth) superMikaMember(ctx context.Context, subject, accessToken string, groups []string) (bool, error) {
	group := a.superMikaGroup
	if group == "" {
		group = "supermika"
	}
	if groups != nil {
		return slices.Contains(groups, group), nil
	}
	// JWT-Standard omits Casdoor groups. Read the authenticated account
	// using its access token and bind the result to the verified ID token.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.accountAPI, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := a.http.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var account struct {
		Status string `json:"status"`
		Data   struct {
			ID     string   `json:"id"`
			Owner  string   `json:"owner"`
			Groups []string `json:"groups"`
		} `json:"data"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&account) != nil ||
		account.Status != "ok" || account.Data.ID != subject {
		return false, errors.New("Casdoor group lookup failed")
	}
	return slices.Contains(account.Data.Groups, group) ||
		(!strings.Contains(group, "/") && account.Data.Owner != "" && slices.Contains(account.Data.Groups, account.Data.Owner+"/"+group)), nil
}

func (s *Server) casdoorCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	query, err := url.ParseQuery(r.URL.RawQuery)
	browser, cookieErr := r.Cookie(casdoorCookieName)
	if err != nil || cookieErr != nil || len(browser.Value) != 64 || len(query["state"]) != 1 || len(query.Get("state")) != 64 {
		writeAuthMessage(w, http.StatusBadRequest, "登录请求已失效，请重新登录")
		return
	}
	verifier, err := s.store.takeCasdoorFlow(query.Get("state"), browser.Value)
	if errors.Is(err, sql.ErrNoRows) {
		writeAuthMessage(w, http.StatusBadRequest, "登录请求已失效，请重新登录")
		return
	}
	if err != nil {
		writeAuthMessage(w, http.StatusServiceUnavailable, "登录暂时不可用，请重试")
		return
	}
	s.setCasdoorCookie(w, r, "", -time.Second)
	if query.Has("error") || len(query["code"]) != 1 || query.Get("code") == "" || len(query.Get("code")) > 4096 {
		writeAuthMessage(w, http.StatusBadRequest, "授权未完成，请重新登录")
		return
	}
	a := s.casdoor
	ctx := oidc.ClientContext(r.Context(), a.http)
	token, err := a.oauth.Exchange(ctx, query.Get("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		log.Printf("Casdoor 授权码交换失败 (%T)", err)
		writeAuthMessage(w, http.StatusBadGateway, "统一登录暂时不可用，请重试")
		return
	}
	rawIDToken, _ := token.Extra("id_token").(string)
	id, err := a.verifier.Verify(ctx, rawIDToken)
	if err != nil || len(id.Audience) != 1 || id.Subject == "" || len(id.Subject) > 255 || id.Nonce != casdoorNonce(verifier) ||
		(id.AccessTokenHash != "" && id.VerifyAccessToken(token.AccessToken) != nil) {
		log.Printf("Casdoor 身份令牌验证失败 (%T)", err)
		writeAuthMessage(w, http.StatusBadGateway, "无法验证统一登录身份，请重试")
		return
	}
	var claims casdoorClaims
	if err := id.Claims(&claims); err != nil {
		writeAuthMessage(w, http.StatusBadGateway, "统一登录返回的账号信息无效")
		return
	}
	claims.Email = normalizeEmail(claims.Email)
	if !claims.EmailVerified || !validEmail(claims.Email) {
		writeAuthMessage(w, http.StatusForbidden, "请先在 Casdoor 验证邮箱，再登录 Mika")
		return
	}
	claims.SuperMika, err = a.superMikaMember(ctx, id.Subject, token.AccessToken, claims.Groups)
	if err != nil {
		log.Printf("Casdoor 无法读取 Mika 用户组 (%T)", err)
	}
	userID, err := s.store.linkCasdoorUser(a.issuer, id.Subject, claims)
	if errors.Is(err, errCasdoorAccountConflict) {
		writeAuthMessage(w, http.StatusConflict, "此邮箱需要人工确认旧 Mika 账号归属，请联系管理员")
		return
	}
	if err == nil {
		err = s.startSessionForIssuer(w, r, userID, a.issuer, false, false)
	}
	if err != nil {
		log.Printf("Casdoor 无法保存 Mika 会话 (%T)", err)
		writeAuthMessage(w, http.StatusServiceUnavailable, "登录暂时不可用，请重试")
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Store) saveCasdoorFlow(state, browser, verifier string) error {
	now := time.Now()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM casdoor_oauth_states WHERE expires_at <= ?`, now.Unix()); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO casdoor_oauth_states (state_hash, browser_hash, verifier, expires_at) VALUES (?, ?, ?, ?)`,
		sessionKey(state), sessionKey(browser), verifier, now.Add(casdoorFlowTTL).Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) takeCasdoorFlow(state, browser string) (string, error) {
	var verifier string
	err := s.db.QueryRow(`DELETE FROM casdoor_oauth_states WHERE state_hash = ? AND browser_hash = ? AND expires_at > ? RETURNING verifier`,
		sessionKey(state), sessionKey(browser), time.Now().Unix()).Scan(&verifier)
	return verifier, err
}

var errCasdoorAccountConflict = errors.New("casdoor account conflict")

func (s *Store) linkCasdoorUser(issuer, subject string, claims casdoorClaims) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var userID string
	err = tx.QueryRow(`SELECT user_id FROM oidc_identities WHERE issuer = ? AND subject = ?`, issuer, subject).Scan(&userID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	linked := err == nil
	// A legacy email is eligible only if ownership was verified and no identity
	// has already claimed it. A linked subject retains its ID after an email change.
	var matchingID, verifiedAt string
	var matches int
	err = tx.QueryRow(`SELECT count(*), coalesce(min(id), ''), coalesce(min(email_verified_at), '') FROM users WHERE lower(trim(email)) = ?`, claims.Email).
		Scan(&matches, &matchingID, &verifiedAt)
	if err != nil {
		return "", err
	}
	if matches > 1 || (matches == 1 && ((linked && matchingID != userID) || (!linked && verifiedAt == ""))) {
		return "", errCasdoorAccountConflict
	}
	stamp := now()
	if !linked {
		userID = matchingID
		if userID == "" {
			userID, err = randomHex(16)
			if err != nil {
				return "", err
			}
			if _, err := tx.Exec(`INSERT INTO users (id, email, first_name, last_name, email_verified_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				userID, claims.Email, claims.FirstName, claims.LastName, stamp, stamp, stamp); err != nil {
				return "", err
			}
		}
		result, err := tx.Exec(`INSERT INTO oidc_identities (issuer, subject, user_id) VALUES (?, ?, ?) ON CONFLICT(user_id) DO NOTHING`, issuer, subject, userID)
		if err != nil {
			return "", err
		}
		inserted, err := result.RowsAffected()
		if err != nil {
			return "", err
		}
		if inserted == 0 {
			return "", errCasdoorAccountConflict
		}
	}
	if _, err := tx.Exec(`UPDATE users SET email = ?, email_verified_at = ?, updated_at = ? WHERE id = ? AND (email <> ? OR email_verified_at = '')`,
		claims.Email, stamp, stamp, userID, claims.Email); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`UPDATE users SET supermika = ?, updated_at = ? WHERE id = ? AND supermika <> ?`,
		claims.SuperMika, stamp, userID, claims.SuperMika); err != nil {
		return "", err
	}
	return userID, tx.Commit()
}
