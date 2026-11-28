package host

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"golang.org/x/oauth2"
)

func TestCasdoorLoginAndRegister(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var issuer string
	var member atomic.Bool
	member.Store(true)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/jwks":
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey}}})
		case "/api/login/oauth/access_token":
			if err := r.ParseForm(); err != nil || r.Form.Get("client_secret") != "secret" || r.Form.Get("redirect_uri") != "https://mika.example"+casdoorCallbackPath {
				t.Error("unexpected token request")
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			v := r.Form.Get("code_verifier")
			if v == "" || oauth2.S256ChallengeFromVerifier(v) != r.Form.Get("code") {
				t.Error("PKCE challenge does not match")
			}
			token, err := jwt.Signed(signer).Claims(jwt.Claims{
				Issuer: issuer, Subject: "casdoor-user", Audience: jwt.Audience{"client"}, Expiry: jwt.NewNumericDate(time.Now().Add(time.Minute)),
			}).Claims(map[string]any{"nonce": casdoorNonce(v), "email": "Verified@Example.com", "email_verified": true}).Serialize()
			if err != nil {
				t.Error(err)
			}
			writeJSON(w, http.StatusOK, map[string]string{"access_token": "access", "token_type": "Bearer", "id_token": token})
		case "/api/get-account":
			if r.Header.Get("Authorization") != "Bearer access" {
				t.Error("account lookup did not use the Casdoor access token")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			groups := []string{"mika/supermika-preview", "other/supermika"}
			if member.Load() {
				groups = append(groups, "mika/supermika")
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"status": "ok",
				"data":   map[string]any{"id": "casdoor-user", "owner": "mika", "groups": groups},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	issuer = provider.URL
	s, _ := securityServer(t)
	s.cfg.PublicOrigin = "https://mika.example"
	s.casdoor, err = newCasdoorAuth(casdoorConfig{Issuer: issuer, ClientID: "client", ClientSecret: "secret"}, s.cfg.PublicOrigin)
	if err != nil {
		t.Fatal(err)
	}
	legacy := securityAccount(t, s, "verified@example.com", "testpassword1")
	legacySession := securitySession(t, s, legacy)
	if _, err := s.store.Insert(legacy.ID, "old task"); err != nil {
		t.Fatal(err)
	}
	handler := s.routes()
	request := func(method, path string, cookie *http.Cookie) *httptest.ResponseRecorder {
		return authed(handler, method, s.cfg.PublicOrigin+path, nil, cookie)
	}
	if got := request("GET", "/api/me", legacySession); got.Code != http.StatusUnauthorized {
		t.Fatalf("legacy session accepted after switch: %d", got.Code)
	}
	for _, path := range []string{"/login", "/register"} {
		start := request("GET", path, nil)
		loc, err := url.Parse(start.Header().Get("Location"))
		wantPath := map[string]string{"/login": "/login/oauth/authorize", "/register": "/signup/oauth/authorize"}[path]
		if err != nil || start.Code != http.StatusFound || loc.Path != wantPath || loc.Query().Get("code_challenge_method") != "S256" {
			t.Fatalf("start %s: %d %v", path, start.Code, loc)
		}
		flow := cookieNamed(start, casdoorCookieName)
		if flow == nil || flow.Path != casdoorCallbackPath || !flow.Secure || !flow.HttpOnly {
			t.Fatalf("invalid flow cookie: %+v", flow)
		}
		callback := casdoorCallbackPath + "?" + url.Values{"state": {loc.Query().Get("state")}, "code": {loc.Query().Get("code_challenge")}}.Encode()
		if got := request("GET", callback, &http.Cookie{Name: flow.Name, Value: strings.Repeat("a", 64)}); got.Code != http.StatusBadRequest {
			t.Fatalf("foreign browser accepted: %d", got.Code)
		}
		result := request("GET", callback, flow)
		session := cookieNamed(result, sessionCookieName)
		if result.Code != http.StatusSeeOther || session == nil || result.Header().Get("Location") != "/" {
			t.Fatalf("callback failed: %d %s", result.Code, result.Body)
		}
		if got := request("GET", callback, flow); got.Code != http.StatusBadRequest {
			t.Fatalf("replayed state accepted: %d", got.Code)
		}
		if got := request("GET", "/api/me", session); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), legacy.ID) ||
			!strings.Contains(got.Body.String(), fmt.Sprintf(`"supermika":%t`, member.Load())) {
			t.Fatalf("legacy account was not linked: %d %s", got.Code, got.Body)
		}
		if got := request("GET", "/api/tasks", session); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "old task") {
			t.Fatalf("legacy task not visible: %d %s", got.Code, got.Body)
		}
		logout := request("POST", "/logout", session)
		if cleared := cookieNamed(logout, sessionCookieName); logout.Code != http.StatusOK || cleared == nil || cleared.MaxAge != -1 || !strings.Contains(logout.Body.String(), "/api/logout?") {
			t.Fatalf("failed to log out: %d %s", logout.Code, logout.Body)
		}
		if got := request("GET", "/api/me", session); got.Code != http.StatusUnauthorized {
			t.Fatalf("revoked session accepted: %d", got.Code)
		}
		member.Store(false)
	}
}

func TestCasdoorAccountLinkUsesStableSubject(t *testing.T) {
	store := openTestStore(t)
	const issuer = "https://sso.example"
	claims := casdoorClaims{Email: "new@example.com", EmailVerified: true}
	id, err := store.linkCasdoorUser(issuer, "subject", claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.linkCasdoorUser(issuer, "other", claims); !errors.Is(err, errCasdoorAccountConflict) {
		t.Fatalf("linked email collision returned %v", err)
	}
	if _, err := store.CreateUser("legacy@example.com", "unverified"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.linkCasdoorUser(issuer, "other", casdoorClaims{Email: "legacy@example.com"}); !errors.Is(err, errCasdoorAccountConflict) {
		t.Fatalf("unverified legacy email returned %v", err)
	}
	claims.Email = "changed@example.com"
	if updated, err := store.linkCasdoorUser(issuer, "subject", claims); err != nil || updated != id {
		t.Fatalf("email change: got %q, %v, want %q", updated, err, id)
	}
	if user, err := store.userByID(id); err != nil || user.Email != claims.Email || user.EmailVerifiedAt == "" {
		t.Fatalf("updated account: %+v, %v", user, err)
	}
}
