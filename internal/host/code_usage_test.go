package host

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCodeQuotaRatesReservationsAndRounding(t *testing.T) {
	for _, tc := range []struct {
		model        string
		output, used int64
	}{
		{modelPro, 24, 4},
		{modelUltra, 18, 5},
	} {
		t.Run(tc.model, func(t *testing.T) {
			store := openTestStore(t)
			seedUser(t, store, "owner")
			s := &Server{store: store, cfg: Config{WeeklyTokenLimit: 40}}
			id, output, err := s.reserveTokens("owner", tc.model, 2, 100, taskModeCode)
			if err != nil || output != tc.output {
				t.Fatalf("code output cap: %d %v", output, err)
			}
			u, err := s.tokenUsage("owner")
			if err != nil || u.Windows[0].Reserved != 10 || u.Windows[1].Reserved != 10 {
				t.Fatalf("quarter-rate reservation: %+v %v", u, err)
			}
			if _, _, err := s.reserveTokens("owner", modelPro, 0, 1, taskModeCode); err == nil {
				t.Fatal("concurrent code request bypassed full reservation")
			}
			// Actual upstream usage may exceed the reservation and must still be charged.
			if err := store.settleTokens(id, 10); err != nil {
				t.Fatal(err)
			}
			if err := store.settleTokens(id, 10); err != nil {
				t.Fatal(err)
			}
			u, _ = s.tokenUsage("owner")
			for _, w := range u.Windows {
				if w.Used != tc.used || w.Reserved != 0 {
					t.Fatalf("settlement: %+v", u)
				}
			}
		})
	}
	store := openTestStore(t)
	seedUser(t, store, "owner")
	s := &Server{store: store}
	// Eight one-token code Pro calls cost 3 units altogether, retaining eighths.
	for _, want := range []int64{1, 1, 2, 2, 2, 3, 3, 3} {
		id, _, err := s.reserveTokens("owner", modelPro, 0, 1, taskModeCode)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.settleTokens(id, 1); err != nil {
			t.Fatal(err)
		}
		u, _ := s.tokenUsage("owner")
		if u.Windows[0].Used != want || u.Windows[1].Used != want {
			t.Fatalf("eighth units lost: %+v want %d", u, want)
		}
	}
	// A free code Lite call must not change the combined Pro charge.
	for _, call := range []struct{ model, mode string }{{modelPro, taskModeWork}, {modelLite, taskModeCode}} {
		id, _, err := s.reserveTokens("owner", call.model, 0, 1, call.mode)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.settleTokens(id, 1); err != nil {
			t.Fatal(err)
		}
	}
	u, _ := s.tokenUsage("owner")
	if u.Windows[0].Used != 5 || u.Windows[1].Used != 5 {
		t.Fatalf("mixed mode rounding: %+v", u)
	}
}

func TestCodeQuotaMigrationPersistenceAndReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	seedUser(t, store, "owner")
	reset := time.Now().Add(time.Hour).Unix()
	// Simulate a database and outstanding work reservation from before this feature.
	for _, table := range []string{"account_token_usage", "account_short_token_usage"} {
		if _, err := store.db.Exec(`DROP TRIGGER ` + table + `_clear_code_discount`); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.Exec(`ALTER TABLE ` + table + ` DROP COLUMN code_discount_quarters`); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.Exec(`INSERT INTO `+table+` (user_id,total_used,pro_used,resets_at) VALUES ('owner',100,11,?)`, reset); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec(`ALTER TABLE token_reservations DROP COLUMN code`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO token_reservations(id,user_id,tokens,pro,resets_at,expires_at) VALUES ('old','owner',4,1,?,?)`, reset, reset); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO short_token_reservations VALUES ('old',?)`, reset); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{store: store}
	u, _ := s.tokenUsage("owner")
	if u.Windows[0].Used != 106 || u.Windows[0].Reserved != 6 || u.Windows[0].ResetsAt.Unix() != reset {
		t.Fatalf("migration changed legacy usage: %+v", u)
	}
	if err := store.settleTokens("old", 4); err != nil {
		t.Fatal(err)
	}
	id, _, err := s.reserveTokens("owner", modelPro, 0, 4, taskModeCode)
	if err != nil {
		t.Fatal(err)
	}
	// Restart with an active discounted reservation.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.store = store
	u, _ = s.tokenUsage("owner")
	if u.Windows[0].Used != 112 || u.Windows[0].Reserved != 2 || u.Windows[1].Reserved != 2 {
		t.Fatalf("reservation lost its discount: %+v", u)
	}
	if err := store.settleTokens(id, 4); err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("owner")
	if u.Windows[0].Used != 113 || u.Windows[1].Used != 113 {
		t.Fatalf("persisted settlement: %+v", u)
	}
	late, _, err := s.reserveTokens("owner", modelUltra, 0, 2, taskModeCode)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE account_short_token_usage SET resets_at=?`, time.Now().Add(-time.Second).Unix()); err != nil {
		t.Fatal(err)
	}
	next, _, err := s.reserveTokens("owner", modelPro, 0, 2, taskModeCode)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.settleTokens(late, 2); err != nil {
		t.Fatal(err)
	}
	if err := store.settleTokens(next, 2); err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("owner")
	if u.Windows[0].Used != 115 || u.Windows[1].Used != 1 || u.Windows[1].Reserved != 0 {
		t.Fatalf("discount leaked across reset: %+v", u)
	}
	// The already-installed RESET app only knows the old raw counter columns.
	for _, table := range []string{"account_token_usage", "account_short_token_usage"} {
		if _, err := store.db.Exec(`UPDATE ` + table + ` SET total_used=0,pro_used=0`); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.Exec(`UPDATE ` + table + ` SET ultra_used=0`); err != nil {
			t.Fatal(err)
		}
	}
	id, _, err = s.reserveTokens("owner", modelPro, 0, 4, taskModeWork)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.settleTokens(id, 4); err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("owner")
	if u.Windows[0].Used != 6 || u.Windows[1].Used != 6 {
		t.Fatalf("legacy RESET left stale discounts: %+v", u)
	}
}

func TestCodeQuotaProxyUsesStoredModeForAllModels(t *testing.T) {
	quota := map[string]int64{modelLite: 0, modelPro: 60, modelUltra: 80}
	for _, mode := range []string{taskModeWork, taskModeCode} {
		for _, model := range []string{modelLite, modelPro, modelUltra} {
			for _, stream := range []bool{false, true} {
				t.Run(mode+"/"+model+"/"+map[bool]string{false: "json", true: "stream"}[stream], func(t *testing.T) {
					s, _ := securityServer(t)
					owner := securityAccount(t, s, "code-meter@example.com", "valid-password")
					cookie := securitySession(t, s, owner)
					if model == modelUltra {
						setSuperMika(t, s.store, owner.ID, true)
					}
					if err := s.saveGitHub(owner.ID, sessionKey(cookie.Value), "", "fixture-token", "oauth", githubConnection{Login: "owner", ID: 1}); err != nil {
						t.Fatal(err)
					}
					task, err := s.store.InsertWithMode(owner.ID, "meter", mode)
					if err != nil {
						t.Fatal(err)
					}
					if err := s.store.SetStatus(task.ID, "running"); err != nil {
						t.Fatal(err)
					}
					upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						var payload struct{ Model string }
						if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Model != model {
							t.Errorf("wrong final model: %+v %v", payload, err)
						}
						if stream {
							w.Header().Set("Content-Type", "text/event-stream")
							io.WriteString(w, "data: {\"usage\":{\"total_tokens\":40}}\n\ndata: {\"usage\":{\"total_tokens\":40}}\n\ndata: [DONE]\n\n")
						} else {
							io.WriteString(w, `{"usage":{"total_tokens":40}}`)
						}
					}))
					defer upstream.Close()
					s.models = upstream.Client()
					s.cfg.OpenAIModel, s.cfg.OpenAIBaseURL, s.cfg.OpenAIAPIKey = modelPro, upstream.URL, "fixture"
					s.cfg.UltraBaseURL, s.cfg.UltraAPIKey = upstream.URL+"/v1", "ultra-fixture"
					body, _ := json.Marshal(map[string]any{"model": modelPro, "stream": stream, "mode": "code", "messages": []any{}})
					req := httptest.NewRequest("POST", "/llm/v1/chat/completions", strings.NewReader(string(body)))
					req.Header.Set("Authorization", "Bearer "+task.Token)
					req.Header.Set("X-Mika-Turn-Model", model)
					req.Header.Set("X-Mika-Mode", "code")
					rec := httptest.NewRecorder()
					s.proxyChat(rec, req)
					if rec.Code != 200 {
						t.Fatalf("proxy: %d %s", rec.Code, rec.Body.String())
					}
					u, err := s.tokenUsage(owner.ID)
					want := quota[model]
					if mode == taskModeCode {
						want /= 4
					}
					if err != nil {
						t.Fatal(err)
					}
					for _, w := range u.Windows {
						if w.Used != want || w.Reserved != 0 || (want == 0 && w.ResetsAt != nil) {
							t.Fatalf("proxy accounting: %+v want %d", u, want)
						}
					}
				})
			}
		}
	}
}

func TestCodeQuotaTitleFallbackAndFailedRequests(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "owner")
	task, err := store.InsertWithMode("owner", "title", taskModeCode)
	if err != nil {
		t.Fatal(err)
	}
	fail, missing := false, false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(503)
			return
		}
		if missing {
			io.WriteString(w, `{"choices":[{"message":{"content":"标题"}}]}`)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"标题"}}],"usage":{"total_tokens":40}}`)
	}))
	defer upstream.Close()
	s := &Server{store: store, models: upstream.Client(), cfg: Config{OpenAIModel: modelPro}}
	call := func() error {
		_, err := completeTitle(t.Context(), s.meteredModels(task), upstream.URL, "fixture", modelPro, task.ID, "用户：测试")
		return err
	}
	if err := call(); err != nil {
		t.Fatal(err)
	}
	u, _ := s.tokenUsage("owner")
	if u.Windows[0].Used != 15 || u.Windows[1].Used != 15 {
		t.Fatalf("title not discounted: %+v", u)
	}
	fail = true
	if err := call(); err == nil {
		t.Fatal("failed title accepted")
	}
	fail, missing = false, true
	if err := call(); err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("owner")
	var total, pro, discount, extraDiscount int64
	if err := store.db.QueryRow(`SELECT total_used,pro_used,code_discount_quarters,code_discount_eighths FROM account_token_usage WHERE user_id='owner'`).Scan(&total, &pro, &discount, &extraDiscount); err != nil {
		t.Fatal(err)
	}
	if total <= 40 || pro != total || discount != total*3 || extraDiscount != total*3 || u.Windows[0].Used != ceilQuotaUnits(total*3) || u.Windows[0].Reserved != 0 {
		t.Fatalf("fallback or failure discounted incorrectly: %+v raw=%d/%d/%d", u, total, pro, discount)
	}
}

func TestCodeQuotaAdditionalDiscountPreservesHalfPriceHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "half-price.sqlite")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	seedUser(t, store, "owner")
	reset := time.Now().Add(time.Hour).Unix()
	for _, table := range []string{"account_token_usage", "account_short_token_usage"} {
		if _, err := store.db.Exec(`DROP TRIGGER ` + table + `_clear_code_discount_eighths`); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.Exec(`ALTER TABLE ` + table + ` DROP COLUMN code_discount_eighths`); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.Exec(`INSERT INTO `+table+` (user_id,total_used,pro_used,code_discount_quarters,resets_at) VALUES ('owner',80,80,240,?)`, reset); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec(`INSERT INTO token_reservations(id,user_id,tokens,pro,code,resets_at,expires_at) VALUES ('half-price','owner',4,1,1,?,?)`, reset, reset); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO short_token_reservations VALUES ('half-price',?)`, reset); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{store: store}
	u, err := s.tokenUsage("owner")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range u.Windows {
		if w.Used != 60 || w.Reserved != 3 || w.ResetsAt.Unix() != reset {
			t.Fatalf("migration changed half-price history: %+v", u)
		}
	}
	if err := store.settleTokens("half-price", 4); err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("owner")
	for _, w := range u.Windows {
		if w.Used != 63 || w.Reserved != 0 {
			t.Fatalf("old request lost its half-price rate: %+v", u)
		}
	}
	id, _, err := s.reserveTokens("owner", modelPro, 0, 4, taskModeCode)
	if err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("owner")
	for _, w := range u.Windows {
		if w.Used != 63 || w.Reserved != 2 {
			t.Fatalf("new reservation not quarter-price: %+v", u)
		}
	}
	if err := store.settleTokens(id, 4); err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("owner")
	for _, w := range u.Windows {
		if w.Used != 65 || w.Reserved != 0 {
			t.Fatalf("new request not quarter-price: %+v", u)
		}
	}
}
