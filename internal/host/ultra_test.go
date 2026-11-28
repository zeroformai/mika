package host

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUltraQuotaBoundaryMixedUsageAndReset(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "owner")
	s := &Server{store: store, cfg: Config{WeeklyTokenLimit: 108}}
	if _, err := store.db.Exec(`INSERT INTO account_short_token_usage(user_id, resets_at) VALUES ('owner', ?)`, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	id, output, err := s.reserveTokens("owner", modelUltra, 2, 100)
	if err != nil || output != 11 {
		t.Fatalf("Ultra output boundary: %d %v", output, err)
	}
	u, err := s.tokenUsage("owner")
	if err != nil || u.Windows[0].Reserved != 26 || u.Windows[1].Reserved != 26 {
		t.Fatalf("2x reservation: %+v %v", u, err)
	}
	if _, _, err := s.reserveTokens("owner", modelUltra, 0, 1); err == nil {
		t.Fatal("Ultra bypassed the remaining one unit")
	}
	if err := store.settleTokens(id, 3); err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{modelPro, modelLite, modelPro} {
		id, _, err := s.reserveTokens("owner", model, 0, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.settleTokens(id, 1); err != nil {
			t.Fatal(err)
		}
	}
	u, _ = s.tokenUsage("owner")
	if u.Windows[0].Used != 9 || u.Windows[1].Used != 9 {
		t.Fatalf("mixed model accounting: %+v", u)
	}
	var total, pro, ultra int64
	if err := store.db.QueryRow(`SELECT total_used, pro_used, ultra_used FROM account_token_usage WHERE user_id = 'owner'`).Scan(&total, &pro, &ultra); err != nil {
		t.Fatal(err)
	}
	if total != 5 || pro != 2 || ultra != 3 {
		t.Fatalf("raw counters: total=%d pro=%d ultra=%d", total, pro, ultra)
	}
	id, _, err = s.reserveTokens("owner", modelUltra, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE account_short_token_usage SET resets_at = ? WHERE user_id = 'owner'`, time.Now().Add(-time.Second).Unix()); err != nil {
		t.Fatal(err)
	}
	newID, _, err := s.reserveTokens("owner", modelPro, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.settleTokens(id, 1); err != nil {
		t.Fatal(err)
	}
	if err := store.settleTokens(newID, 1); err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("owner")
	if u.Windows[0].Used != 13 || u.Windows[1].Used != 2 {
		t.Fatalf("late Ultra settlement crossed reset: %+v", u)
	}
}

func TestUltraMigrationPreservesLegacyUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	dsn, err := sqliteDSN(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	legacy := strings.ReplaceAll(schema, "\tultra_used INTEGER NOT NULL DEFAULT 0,\n", "")
	legacy = strings.ReplaceAll(legacy, "\tultra INTEGER NOT NULL DEFAULT 0,\n", "")
	if _, err := db.Exec(legacy); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	seedUser(t, store, "owner")
	reset := time.Now().Add(time.Hour).Unix()
	if _, err := store.db.Exec(`INSERT INTO account_token_usage(user_id,total_used,pro_used,resets_at) VALUES ('owner',100,11,?)`, reset); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	s := &Server{store: store}
	id, _, err := s.reserveTokens("owner", modelUltra, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.settleTokens(id, 10); err != nil {
		t.Fatal(err)
	}
	u, err := s.tokenUsage("owner")
	if err != nil || u.Windows[0].Used != 126 || u.Windows[0].ResetsAt.Unix() != reset || u.Windows[1].Used != 20 {
		t.Fatalf("migrated counters: %+v %v", u, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.store = store
	u, err = s.tokenUsage("owner")
	if err != nil || u.Windows[0].Used != 126 || u.Windows[1].Used != 20 {
		t.Fatalf("Ultra usage lost on reopen: %+v %v", u, err)
	}
}

func TestUltraTwoXPreservesLegacyRatesAcrossRestart(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		mode                  string
		code                  int
		discount, extra, used int64
		reserved              int64
	}{
		{"work", taskModeWork, 0, 0, 0, 20, 8},
		{"half-price-code", taskModeCode, 1, 40, 0, 10, 2},
		{"quarter-price-code", taskModeCode, 2, 40, 40, 5, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "ultra-pricing.sqlite")
			store, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			seedUser(t, store, "owner")
			reset := time.Now().Add(time.Hour).Unix()
			for _, table := range []string{"account_token_usage", "account_short_token_usage"} {
				if _, err := store.db.Exec(`INSERT INTO `+table+` (user_id,total_used,ultra_used,code_discount_quarters,code_discount_eighths,resets_at) VALUES ('owner',4,4,?,?,?)`, tc.discount, tc.extra, reset); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := store.db.Exec(`INSERT INTO token_reservations(id,user_id,tokens,pro,ultra,code,resets_at,expires_at) VALUES ('old','owner',4,0,1,?,?,?)`, tc.code, reset, reset); err != nil {
				t.Fatal(err)
			}
			if _, err := store.db.Exec(`INSERT INTO short_token_reservations VALUES ('old',?)`, reset); err != nil {
				t.Fatal(err)
			}
			s := &Server{store: store}
			id, _, err := s.reserveTokens("owner", modelUltra, 0, 4, tc.mode)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			store, err = Open(path)
			if err != nil {
				t.Fatal(err)
			}
			s.store = store
			check := func(used, reserved int64) {
				t.Helper()
				u, err := s.tokenUsage("owner")
				if err != nil {
					t.Fatal(err)
				}
				for _, w := range u.Windows {
					if w.Used != used || w.Reserved != reserved || w.ResetsAt.Unix() != reset {
						t.Fatalf("price version lost: %+v want used=%d reserved=%d", u, used, reserved)
					}
				}
			}
			check(tc.used, tc.used+tc.reserved)
			if err := store.settleTokens("old", 4); err != nil {
				t.Fatal(err)
			}
			check(tc.used*2, tc.reserved)
			if err := store.settleTokens(id, 4); err != nil {
				t.Fatal(err)
			}
			check(tc.used*2+tc.reserved, 0)
			// Single-token code calls retain the fractional 0.5x charge in the
			// shared ledger instead of rounding up on every response.
			for i := int64(1); i <= 2; i++ {
				next, _, err := s.reserveTokens("owner", modelUltra, 0, 1, taskModeCode)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.settleTokens(next, 1); err != nil {
					t.Fatal(err)
				}
				check(tc.used*2+tc.reserved+1, 0)
			}
		})
	}
}

func TestUltraProxyRoutesCredentialsAndMetersFinalModel(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "stream"}[streaming], func(t *testing.T) {
			mainCalls, ultraCalls := 0, 0
			fail := false
			main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mainCalls++
				if r.Header.Get("Authorization") != "Bearer main-key" {
					t.Error("wrong main credential")
				}
				_, _ = io.WriteString(w, `{"usage":{"total_tokens":2}}`)
			}))
			defer main.Close()
			ultra := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ultraCalls++
				if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer ultra-key" {
					t.Error("wrong Ultra endpoint or credential")
				}
				var payload struct {
					Model         string
					StreamOptions struct {
						IncludeUsage bool `json:"include_usage"`
					} `json:"stream_options"`
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				if payload.Model != modelUltra || (streaming && !payload.StreamOptions.IncludeUsage) {
					t.Errorf("wrong Ultra payload: %+v", payload)
				}
				if fail {
					w.WriteHeader(503)
					return
				}
				if streaming {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: {\"usage\":{\"total_tokens\":3}}\n\ndata: {\"usage\":{\"total_tokens\":3}}\n\ndata: [DONE]\n\n")
				} else {
					_, _ = io.WriteString(w, `{"usage":{"total_tokens":3}}`)
				}
			}))
			defer ultra.Close()
			store := openTestStore(t)
			seedUser(t, store, "owner")
			setSuperMika(t, store, "owner", true)
			task, err := store.Insert("owner", "")
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SetStatus(task.ID, "running"); err != nil {
				t.Fatal(err)
			}
			s := &Server{store: store, models: ultra.Client(), cfg: Config{OpenAIBaseURL: main.URL, OpenAIAPIKey: "main-key", OpenAIModel: modelPro, UltraBaseURL: ultra.URL + "/v1", UltraAPIKey: "ultra-key"}}
			s.taskModels.Store(task.ID, modelLite)
			post := func(model string) *httptest.ResponseRecorder {
				body, _ := json.Marshal(map[string]any{"model": modelPro, "stream": streaming, "messages": []any{}})
				req := httptest.NewRequest("POST", "/llm/v1/chat/completions", strings.NewReader(string(body)))
				req.Header.Set("Authorization", "Bearer "+task.Token)
				req.Header.Set("X-Mika-Turn-Model", model)
				rec := httptest.NewRecorder()
				s.proxyChat(rec, req)
				return rec
			}
			// A queued Lite choice and missing primary credentials cannot override Ultra.
			s.cfg.OpenAIAPIKey = ""
			if rec := post(modelUltra); rec.Code != 200 {
				t.Fatalf("Ultra request: %d %s", rec.Code, rec.Body.String())
			}
			fail = true
			if rec := post(modelUltra); rec.Code != 503 {
				t.Fatalf("Ultra failure: %d", rec.Code)
			}
			s.cfg.OpenAIAPIKey = "main-key"
			if rec := post(modelPro); rec.Code != 200 {
				t.Fatalf("Pro request: %d", rec.Code)
			}
			u, err := s.tokenUsage("owner")
			if err != nil || len(u.Windows) != 1 || u.Windows[0].Used != 9 || u.Windows[0].Reserved != 0 || mainCalls != 1 || ultraCalls != 2 {
				t.Fatalf("routing or accounting: %+v calls=%d/%d err=%v", u, mainCalls, ultraCalls, err)
			}
		})
	}
}

func TestUltraContextUsesOwnProviderAndCache(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer ultra-key" {
			t.Error("metadata sent to wrong provider")
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"gpt-6.2-sol","context_length":12345}]}`)
	}))
	defer upstream.Close()
	s := &Server{cfg: Config{DataDir: t.TempDir(), OpenAIModel: modelPro, OpenAIBaseURL: "https://unused.invalid", UltraBaseURL: upstream.URL + "/v1", UltraAPIKey: "ultra-key"}, quick: upstream.Client()}
	for i := 0; i < 2; i++ {
		info, err := s.modelContext(t.Context(), modelUltra)
		if err != nil || info.Model != modelUltra || info.ContextTokens != 12345 {
			t.Fatalf("Ultra context: %+v %v", info, err)
		}
	}
	if calls != 1 || s.modelContextCachePath(modelUltra) == s.modelContextCachePath(modelPro) {
		t.Fatal("context caches were not isolated")
	}
	s.cfg.UltraContextTokens = 1_000_000
	info, err := s.modelContext(t.Context(), modelUltra)
	if err != nil || info.ContextTokens != 1_000_000 || info.Source != "MIKA_ULTRA_CONTEXT_TOKENS" || calls != 1 {
		t.Fatalf("manual Ultra budget: %+v %v", info, err)
	}
}
