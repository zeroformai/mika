package host

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUsagePercentageIgnoresReservations(t *testing.T) {
	for _, mode := range []string{taskModeWork, taskModeCode} {
		for _, model := range []string{modelPro, modelUltra} {
			t.Run(mode+"/"+model, func(t *testing.T) {
				store := openTestStore(t)
				seedUser(t, store, "owner")
				s := &Server{store: store, cfg: Config{WeeklyTokenLimit: 4000}}
				seed, _, err := s.reserveTokens("owner", modelPro, 0, 100)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.settleTokens(seed, 100); err != nil {
					t.Fatal(err)
				}
				baseline, err := s.tokenUsage("owner")
				if err != nil {
					t.Fatal(err)
				}
				check := func(reserved bool) accountUsage {
					t.Helper()
					u, err := s.tokenUsage("owner")
					if err != nil {
						t.Fatal(err)
					}
					for i, w := range u.Windows {
						before := baseline.Windows[i]
						if w.Used != before.Used || w.RemainingPercent != before.RemainingPercent || !w.ResetsAt.Equal(*before.ResetsAt) || (w.Reserved > 0) != reserved {
							t.Fatalf("reservation changed displayed usage: before=%+v after=%+v", before, w)
						}
					}
					return u
				}
				for _, outcome := range []string{"failure", "expiry", "success"} {
					id, _, err := s.reserveTokens("owner", model, 50, 100, mode)
					if err != nil {
						t.Fatal(err)
					}
					check(true)
					if outcome == "expiry" {
						if _, err := store.db.Exec(`UPDATE token_reservations SET expires_at = ? WHERE id = ?`, time.Now().Add(-time.Second).Unix(), id); err != nil {
							t.Fatal(err)
						}
						check(false)
						continue
					}
					tokens := int64(0)
					if outcome == "success" {
						tokens = 40
					}
					if err := store.settleTokens(id, tokens); err != nil {
						t.Fatal(err)
					}
					if outcome == "failure" {
						check(false)
					}
				}
				settled, err := s.tokenUsage("owner")
				if err != nil {
					t.Fatal(err)
				}
				for i, w := range settled.Windows {
					want := baseline.Windows[i].Used + ceilQuotaUnits(40*modelQuotaEighths(model, mode))
					percent := int(float64(w.Limit-want) / float64(w.Limit) * 100)
					if w.Used != want || w.Reserved != 0 || w.RemainingPercent != percent || w.RemainingPercent > baseline.Windows[i].RemainingPercent {
						t.Fatalf("settlement did not reduce displayed percentage: %+v want used=%d percent=%d", w, want, percent)
					}
				}
			})
		}
	}
}

func TestTokenQuotaReservationSettlementResetAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	seedUser(t, store, "owner")
	seedUser(t, store, "other")
	s := &Server{store: store, cfg: Config{WeeklyTokenLimit: 24000}}
	id, output, err := s.reserveTokens("owner", modelPro, 1000, 4000)
	if err != nil || output != 3000 {
		t.Fatalf("reservation: %s %d %v", id, output, err)
	}
	if _, _, err := s.reserveTokens("owner", modelPro, 1, 1); err == nil {
		t.Fatal("concurrent Pro request exceeded reservation")
	}
	if err := store.settleTokens(id, 2500); err != nil {
		t.Fatal(err)
	}
	// Settling the same reservation twice must not charge twice.
	if err := store.settleTokens(id, 2500); err != nil {
		t.Fatal(err)
	}
	u, _ := s.tokenUsage("owner")
	if len(u.Windows) != 2 || u.Windows[0].Used != 3750 || u.Windows[1].Used != 3750 || u.Windows[0].Reserved != 0 {
		t.Fatalf("settled usage: %+v", u)
	}
	id, _, err = s.reserveTokens("owner", modelLite, 100, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.settleTokens(id, 800); err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("owner")
	if u.Windows[0].Used != 3750 {
		t.Fatalf("mixed model weighting: %+v", u)
	}
	other, _ := s.tokenUsage("other")
	if other.Windows[0].Used != 0 || other.Windows[0].ResetsAt != nil {
		t.Fatal("usage leaked across accounts")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s.store = store
	u, _ = s.tokenUsage("owner")
	if u.Windows[0].Used != 3750 {
		t.Fatal("usage lost on restart")
	}
	if _, err := store.db.Exec(`UPDATE account_token_usage SET resets_at = ? WHERE user_id = ?`, time.Now().Add(-time.Second).Unix(), "owner"); err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("owner")
	if u.Windows[0].Used != 0 || u.Windows[0].RemainingPercent != 100 {
		t.Fatal("expired usage remained")
	}
	id, _, err = s.reserveTokens("owner", modelPro, 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.settleTokens(id, 123); err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("owner")
	if u.Windows[0].Used != 185 || u.Windows[1].Used != 3935 {
		t.Fatal("new week did not start fresh")
	}
}

func TestFiveHourAllowanceRatioAndIndependentResets(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "owner")
	s := &Server{store: store}
	u, err := s.tokenUsage("owner")
	if err != nil || u.Windows[1].Limit*4 != u.Windows[0].Limit {
		t.Fatalf("five-hour allowance must be 25%%: %+v %v", u, err)
	}
	for cycle := int64(1); cycle <= 4; cycle++ {
		id, output, err := s.reserveTokens("owner", modelPro, 0, 5_000_000)
		if err != nil || output != 5_000_000 {
			t.Fatalf("cycle %d reservation: %d %v", cycle, output, err)
		}
		if err := store.settleTokens(id, 5_000_000); err != nil {
			t.Fatal(err)
		}
		u, _ = s.tokenUsage("owner")
		if u.Windows[0].Used != cycle*7_500_000 || u.Windows[1].Used != 7_500_000 || u.Windows[1].RemainingPercent != 0 {
			t.Fatalf("cycle %d usage: %+v", cycle, u)
		}
		if cycle == 1 && (u.Windows[1].ResetsAt.Sub(u.ServerNow) > 5*time.Hour || u.Windows[1].ResetsAt.Sub(u.ServerNow) < 5*time.Hour-time.Minute) {
			t.Fatal("short period is not five hours")
		}
		if _, _, err := s.reserveTokens("owner", modelPro, 0, 1); err == nil {
			t.Fatal("Pro bypassed exhausted five-hour period")
		}
		if _, err := store.db.Exec(`UPDATE account_short_token_usage SET resets_at = ? WHERE user_id = 'owner'`, time.Now().Add(-time.Second).Unix()); err != nil {
			t.Fatal(err)
		}
		u, _ = s.tokenUsage("owner")
		if u.Windows[0].Used != cycle*7_500_000 || u.Windows[1].Used != 0 || u.Windows[1].RemainingPercent != 100 {
			t.Fatal("five-hour reset changed weekly usage")
		}
	}
	for _, model := range []string{modelPro, modelUltra} {
		_, _, err := s.reserveTokens("owner", model, 0, 1)
		var quota *tokenQuotaError
		if !errors.As(err, &quota) || quota.kind != "weekly" {
			t.Fatalf("weekly exhaustion must still block after five-hour reset: %v", err)
		}
	}
}

func TestLateSettlementStaysInOriginalFiveHourPeriod(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "owner")
	s := &Server{store: store}
	if _, err := store.db.Exec(`INSERT INTO account_short_token_usage(user_id, total_used, pro_used, resets_at) VALUES ('owner', 0, 0, ?)`, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	oldID, _, err := s.reserveTokens("owner", modelPro, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE account_short_token_usage SET resets_at = ? WHERE user_id = 'owner'`, time.Now().Add(-time.Second).Unix()); err != nil {
		t.Fatal(err)
	}
	newID, _, err := s.reserveTokens("owner", modelPro, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.settleTokens(oldID, 100); err != nil {
		t.Fatal(err)
	}
	u, _ := s.tokenUsage("owner")
	if u.Windows[0].Used != 150 || u.Windows[1].Used != 0 || u.Windows[1].Reserved != 300 {
		t.Fatalf("old response charged the new short period: %+v", u)
	}
	if err := store.settleTokens(newID, 200); err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("owner")
	if u.Windows[0].Used != 450 || u.Windows[1].Used != 300 || u.Windows[1].Reserved != 0 {
		t.Fatalf("new response was not settled to both current periods: %+v", u)
	}
}

func TestQuotaErrorUsesLaterBlockingReset(t *testing.T) {
	weekReset, shortReset := time.Now().Add(time.Minute), time.Now().Add(time.Hour)
	u := accountUsage{Windows: []usageWindow{
		{Kind: "weekly", Limit: 100, Used: 100, ResetsAt: &weekReset},
		{Kind: "five_hour", Limit: 25, Used: 25, ResetsAt: &shortReset},
	}}
	quota := quotaErrorFor(u, 1)
	if quota == nil || quota.kind != "five_hour" {
		t.Fatal("retry time must wait for both blocking periods")
	}
	rec := httptest.NewRecorder()
	writeTokenQuotaError(rec, quota)
	if rec.Code != 429 || !strings.Contains(rec.Body.String(), "5 小时") || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("quota response: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSharedQuotaPreservesLegacyUsageAndHalfUnits(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "owner")
	seedUser(t, store, "legacy")
	s := &Server{store: store}
	for _, want := range []int64{2, 3, 5, 6} {
		id, _, err := s.reserveTokens("owner", modelPro, 0, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.settleTokens(id, 1); err != nil {
			t.Fatal(err)
		}
		u, _ := s.tokenUsage("owner")
		if u.Windows[0].Used != want {
			t.Fatalf("odd Pro counts should round only the accumulated sum: got %d, want %d", u.Windows[0].Used, want)
		}
	}
	reset := time.Now().Add(2 * 24 * time.Hour).Unix()
	if _, err := store.db.Exec(`INSERT INTO account_token_usage(user_id, total_used, pro_used, resets_at) VALUES ('legacy', 100, 11, ?)`, reset); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO token_reservations(id, user_id, tokens, pro, resets_at, expires_at) VALUES ('legacy-pending', 'legacy', 3, 1, ?, ?)`, reset, time.Now().Add(time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	u, _ := s.tokenUsage("legacy")
	if len(u.Windows) != 2 || u.Windows[0].Used != 106 || u.Windows[0].Reserved != 5 || u.Windows[0].ResetsAt.Unix() != reset || u.Windows[1].Used != 0 || u.Windows[1].ResetsAt != nil {
		t.Fatalf("legacy usage or pending reservation was not weighted while preserving reset: %+v", u)
	}
	if err := store.settleTokens("legacy-pending", 4); err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("legacy")
	if u.Windows[0].Used != 112 || u.Windows[0].Reserved != 0 {
		t.Fatalf("legacy reservation settlement: %+v", u)
	}
}

func TestRetiredAstraReservationRetainsOriginalRate(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "owner")
	s := &Server{store: store}
	reset := time.Now().Add(time.Hour).Unix()
	for _, table := range []string{"account_token_usage", "account_short_token_usage"} {
		if _, err := store.db.Exec(`INSERT INTO `+table+` (user_id, resets_at) VALUES ('owner', ?)`, reset); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec(`INSERT INTO token_reservations(id, user_id, tokens, pro, code, astra_rate_eighths, resets_at, expires_at)
		VALUES ('retired', 'owner', 16, 0, 2, 1, ?, ?)`, reset, reset); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO short_token_reservations VALUES ('retired', ?)`, reset); err != nil {
		t.Fatal(err)
	}
	check := func(used, reserved int64) {
		t.Helper()
		u, err := s.tokenUsage("owner")
		if err != nil || len(u.Windows) != 2 {
			t.Fatalf("usage: %+v %v", u, err)
		}
		for _, w := range u.Windows {
			if w.Used != used || w.Reserved != reserved {
				t.Fatalf("%s: got %+v, want used=%d reserved=%d", w.Kind, w, used, reserved)
			}
		}
	}
	check(0, 2)
	if err := store.settleTokens("retired", 8); err != nil {
		t.Fatal(err)
	}
	check(1, 0)
}

func TestProWeightedOutputBoundary(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "owner")
	s := &Server{store: store, cfg: Config{WeeklyTokenLimit: 20}}
	id, output, err := s.reserveTokens("owner", modelPro, 2, 10)
	if err != nil || output != 1 {
		t.Fatalf("weighted budget should allow only one output token: output=%d err=%v", output, err)
	}
	u, _ := s.tokenUsage("owner")
	if u.Windows[0].Reserved != 5 || u.Windows[1].Reserved != 5 {
		t.Fatalf("odd weighted reservation exceeded budget: %+v", u)
	}
	if err := store.settleTokens(id, 3); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.reserveTokens("owner", modelPro, 0, 1); err == nil {
		t.Fatal("Pro passed the exhausted shared budget")
	}
}

func TestTokenQuotaConcurrentReservations(t *testing.T) {
	store := openTestStore(t)
	seedUser(t, store, "owner")
	s := &Server{store: store, cfg: Config{WeeklyTokenLimit: 3600}}
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := s.reserveTokens("owner", modelPro, 50, 50)
			if err == nil {
				accepted.Add(1)
			} else {
				var quota *tokenQuotaError
				if !errors.As(err, &quota) {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 6 {
		t.Fatalf("accepted %d reservations", accepted.Load())
	}
	u, _ := s.tokenUsage("owner")
	if u.Windows[0].Reserved != 900 || u.Windows[1].Reserved != 900 {
		t.Fatalf("reservations: %+v", u)
	}
	_, _, err := s.reserveTokens("owner", modelPro, 50, 50)
	if err == nil {
		t.Fatal("shared reservation exhaustion must block Pro")
	}
	_, err = store.db.Exec(`UPDATE token_reservations SET expires_at = ?`, time.Now().Add(-time.Second).Unix())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.reserveTokens("owner", modelPro, 50, 50); err != nil {
		t.Fatal("stale reservation did not expire:", err)
	}
}

func TestTokenQuotaProxyMetersActualModelAndBlocks(t *testing.T) {
	var upstreamCalls int
	stream := true
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		var payload map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		var options struct {
			IncludeUsage bool `json:"include_usage"`
		}
		_ = json.Unmarshal(payload["stream_options"], &options)
		if stream && !options.IncludeUsage {
			t.Error("missing streaming usage request")
		}
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			for _, part := range []string{"data: {\"choices\":[]}\n\ndata: {\"us", "age\":{\"prompt_tokens\":2000000,\"completion_tokens\":3000000,\"total_tokens\":5000000}}\n\n", "data: {\"usage\":{\"total_tokens\":5000000}}\n\ndata: [DONE]\n\n"} {
				_, _ = io.WriteString(w, part)
				w.(http.Flusher).Flush()
			}
		} else {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[],"usage":{"prompt_tokens":15000000,"completion_tokens":5000000}}`)
		}
	}))
	defer upstream.Close()
	store := openTestStore(t)
	seedUser(t, store, "owner")
	task, _ := store.Insert("owner", "")
	_ = store.SetStatus(task.ID, "running")
	s := &Server{store: store, cfg: Config{OpenAIBaseURL: upstream.URL, OpenAIAPIKey: "secret", OpenAIModel: modelPro}, models: upstream.Client()}
	post := func(model string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/llm/v1/chat/completions", strings.NewReader(`{"model":"`+modelLite+`","stream":true,"messages":[{"role":"user","content":"hello"}]}`))
		req.Header.Set("Authorization", "Bearer "+task.Token)
		req.Header.Set("X-Mika-Turn-Model", model)
		rec := httptest.NewRecorder()
		s.proxyChat(rec, req)
		return rec
	}
	if rec := post(modelPro); rec.Code != 200 || !strings.Contains(rec.Body.String(), "[DONE]") {
		t.Fatalf("first call: %d %s", rec.Code, rec.Body.String())
	}
	u, _ := s.tokenUsage("owner")
	if len(u.Windows) != 2 || u.Windows[0].Used != 7_500_000 || u.Windows[1].Used != 7_500_000 {
		t.Fatalf("actual model or repeated frames miscounted: %+v", u)
	}
	if rec := post(modelPro); rec.Code != 429 || !strings.Contains(rec.Body.String(), "quota_exceeded") || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("Pro limit: %d %s", rec.Code, rec.Body.String())
	}
	if upstreamCalls != 1 {
		t.Fatal("blocked request reached upstream")
	}
	if rec := post(modelLite); rec.Code != 200 {
		t.Fatalf("free Lite blocked: %d %s", rec.Code, rec.Body.String())
	}
	if upstreamCalls != 2 {
		t.Fatal("free Lite did not reach upstream")
	}
	u, _ = s.tokenUsage("owner")
	for _, w := range u.Windows {
		if w.Used != 7_500_000 || w.Reserved != 0 {
			t.Fatalf("Lite changed exhausted usage: %+v", u)
		}
	}
}

func TestMeteredTitleAndUpstreamFailure(t *testing.T) {
	fail := true
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":"unavailable"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"Quota title"}}],"usage":{"prompt_tokens":30,"completion_tokens":10,"total_tokens":40}}`)
	}))
	defer upstream.Close()
	store := openTestStore(t)
	seedUser(t, store, "owner")
	task, _ := store.Insert("owner", "")
	s := &Server{store: store, models: upstream.Client(), cfg: Config{OpenAIModel: modelPro}}
	call := func() error {
		_, err := completeTitle(t.Context(), s.meteredModels(task), upstream.URL, "secret", modelPro, task.ID, "用户：测试用量")
		return err
	}
	if err := call(); err == nil {
		t.Fatal("upstream error swallowed")
	}
	u, _ := s.tokenUsage("owner")
	if u.Windows[0].Used != 0 || u.Windows[0].Reserved != 0 {
		t.Fatalf("failed upstream charged: %+v", u)
	}
	fail = false
	if err := call(); err != nil {
		t.Fatal(err)
	}
	u, _ = s.tokenUsage("owner")
	if u.Windows[0].Used != 60 || u.Windows[0].Reserved != 0 {
		t.Fatalf("title was not metered: %+v", u)
	}
}

func TestTokenUsageBodyMissingUsageAndInterruptedStream(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		sse        bool
		want       int64
	}{
		{"JSON", `{"usage":{"total_tokens":15}}`, false, 15},
		{"empty usage", `{"usage":{}}`, false, 100 + int64(len(`{"usage":{}}`))},
		{"no newline", `data: {"usage":{"total_tokens":23}}`, true, 23},
		{"missing usage", "data: [DONE]\n\n", true, 114},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			var charged int64
			b := &tokenUsageBody{ReadCloser: io.NopCloser(strings.NewReader(tc.body)), sse: tc.sse, input: 100, output: 1000, settle: func(n int64, _ bool) { calls++; charged = n }}
			if _, err := io.Copy(io.Discard, b); err != nil {
				t.Fatal(err)
			}
			_ = b.Close()
			_ = b.Close()
			if calls != 1 || charged != tc.want {
				t.Fatalf("charged %d in %d calls, want %d", charged, calls, tc.want)
			}
		})
	}
	calls := 0
	b := &tokenUsageBody{ReadCloser: io.NopCloser(strings.NewReader("data: partial response")), sse: true, input: 100, output: 1000, settle: func(n int64, _ bool) {
		calls++
		if n != 104 {
			t.Errorf("partial charge %d", n)
		}
	}}
	_, _ = b.Read(make([]byte, 4))
	_ = b.Close()
	if calls != 1 {
		t.Fatal("interrupted stream was not settled")
	}
}

func TestUsageAPIAuthenticationAndIsolation(t *testing.T) {
	f := newMessageConcurrencyFixture(t)
	if rec := request(f.handler, httptest.NewRequest("GET", "/api/usage", nil)); rec.Code != 401 {
		t.Fatal("unauthenticated usage exposed")
	}
	id, _, err := f.s.reserveTokens(f.tasks[0].UserID, modelPro, 100, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.store.settleTokens(id, 123); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		cookie *http.Cookie
		want   int64
	}{{f.session, 185}, {f.other, 0}} {
		req := httptest.NewRequest("GET", "/api/usage?user_id="+f.tasks[0].UserID, nil)
		req.AddCookie(tc.cookie)
		rec := request(f.handler, req)
		var usage accountUsage
		if err := json.Unmarshal(rec.Body.Bytes(), &usage); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || usage.Windows[0].Used != tc.want {
			t.Fatalf("usage API: %d %s", rec.Code, rec.Body.String())
		}
	}
	_, err = f.s.store.db.Exec(`UPDATE account_token_usage SET total_used = 30000000 WHERE user_id = ?`, f.tasks[0].UserID)
	if err != nil {
		t.Fatal(err)
	}
	if rec := f.post(0, ""); rec.Code != 429 || !strings.Contains(rec.Body.String(), "quota_exceeded") {
		t.Fatalf("exhausted message admitted: %d %s", rec.Code, rec.Body.String())
	}
	if messages, _ := f.s.store.Messages(f.tasks[0].ID); len(messages) != 0 || f.forwards != 0 {
		t.Fatal("exhausted message stored or forwarded")
	}
}

func TestCreateTaskRejectsExhaustedQuotaBeforeCreatingContainer(t *testing.T) {
	s, handler := securityServer(t)
	user := securityAccount(t, s, "quota-create@example.com", "password123")
	cookie := securitySession(t, s, user)
	for _, kind := range []string{"weekly", "five_hour", "reserved"} {
		t.Run(kind, func(t *testing.T) {
			if _, err := s.store.db.Exec(`DELETE FROM token_reservations; DELETE FROM account_token_usage; DELETE FROM account_short_token_usage;`); err != nil {
				t.Fatal(err)
			}
			if kind == "reserved" {
				if _, _, err := s.reserveTokens(user.ID, modelPro, 0, 5_000_000); err != nil {
					t.Fatal(err)
				}
			} else {
				table, limit := "account_token_usage", 30_000_000
				if kind == "five_hour" {
					table, limit = "account_short_token_usage", 7_500_000
				}
				if _, err := s.store.db.Exec(`INSERT INTO `+table+`(user_id, total_used, pro_used, resets_at) VALUES (?, ?, 0, ?)`, user.ID, limit, time.Now().Add(time.Hour).Unix()); err != nil {
					t.Fatal(err)
				}
			}
			req := httptest.NewRequest("POST", "/api/tasks", strings.NewReader(`{"title":"blocked"}`))
			req.AddCookie(cookie)
			rec := request(handler, req)
			var body struct {
				Code  string       `json:"code"`
				Kind  string       `json:"blocked_kind"`
				Usage accountUsage `json:"usage"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			want := kind
			if kind == "reserved" {
				want = "five_hour"
			}
			if rec.Code != 429 || body.Code != "quota_exceeded" || body.Kind != want || len(body.Usage.Windows) != 2 || rec.Header().Get("Retry-After") == "" {
				t.Fatalf("quota did not reject before Docker: %d %s", rec.Code, rec.Body.String())
			}
			tasks, err := s.store.ListByUser(user.ID)
			if err != nil || len(tasks) != 0 {
				t.Fatalf("blocked creation wrote tasks: %+v %v", tasks, err)
			}
		})
	}
}
