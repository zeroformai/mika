package host

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDesktopChatUsesSessionAndWorkQuota(t *testing.T) {
	s, handler := securityServer(t)
	account := securityAccount(t, s, "desktop@example.com", "valid-password1")
	cookie := securitySession(t, s, account)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body struct {
			Model    string            `json:"model"`
			Messages []desktopMessage  `json:"messages"`
			Tools    []json.RawMessage `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Model != modelPro || len(body.Tools) != 3 || len(body.Messages) != 2 || body.Messages[0].Role != "system" ||
			r.Header.Get("Authorization") != "Bearer provider-test-key" || r.Header.Get(opencodeSessionHeader) == "" {
			t.Errorf("unexpected upstream request: model=%q messages=%d tools=%d", body.Model, len(body.Messages), len(body.Tools))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"hello"}}],"usage":{"total_tokens":5000000}}`)
	}))
	defer upstream.Close()
	s.cfg.OpenAIBaseURL, s.cfg.OpenAIAPIKey, s.cfg.OpenAIModel = upstream.URL, "provider-test-key", modelLite
	s.models = upstream.Client()

	post := func(cookie *http.Cookie, owner string, origin string) *httptest.ResponseRecorder {
		input := fmt.Sprintf(`{"account":%q,"conversation":"00000000000000000000000000000001","model":"iceman-contributor-free","messages":[{"role":"user","content":"hello"}]}`, owner)
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/api/desktop/chat", strings.NewReader(input))
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	for _, tc := range []struct {
		cookie *http.Cookie
		owner  string
		origin string
		want   int
	}{
		{nil, account.ID, "", http.StatusUnauthorized},
		{cookie, "other-account", "", http.StatusConflict},
		{cookie, account.ID, "https://example.org", http.StatusForbidden},
		{cookie, account.ID, "", http.StatusOK},
		{cookie, account.ID, "", http.StatusTooManyRequests},
	} {
		if rec := post(tc.cookie, tc.owner, tc.origin); rec.Code != tc.want {
			t.Fatalf("status %d, wanted %d: %s", rec.Code, tc.want, rec.Body.String())
		}
	}
	usage, err := s.tokenUsage(account.ID)
	if err != nil || calls.Load() != 1 || len(usage.Windows) != 2 || usage.Windows[0].Used != 7_500_000 || usage.Windows[1].Used != 7_500_000 {
		t.Fatalf("calls=%d, usage=%+v, err=%v", calls.Load(), usage, err)
	}
}
