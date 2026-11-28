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

func TestTokenActivityMeteringAllModelsAndFailures(t *testing.T) {
	for _, model := range []string{modelLite, modelPro, modelUltra} {
		for _, mode := range []string{taskModeWork, taskModeCode} {
			for _, stream := range []bool{false, true} {
				t.Run(model+"/"+mode+"/"+map[bool]string{false: "json", true: "sse"}[stream], func(t *testing.T) {
					store := openTestStore(t)
					seedUser(t, store, "owner")
					seedUser(t, store, "other")
					failed, missing, interrupted := false, false, false
					upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if failed {
							w.WriteHeader(503)
							return
						}
						if stream {
							w.Header().Set("Content-Type", "text/event-stream")
							if !missing {
								// Cumulative repeated frames must count exactly once.
								io.WriteString(w, "data: {\"usage\":{\"prompt_tokens\":30,\"completion_tokens\":10}}\n\ndata: {\"usage\":{\"total_tokens\":40}}\n\n")
							}
							io.WriteString(w, "data: [DONE]\n\n")
						} else if missing {
							io.WriteString(w, `{"choices":[]}`)
						} else {
							io.WriteString(w, `{"usage":{"prompt_tokens":30,"completion_tokens":10,"total_tokens":40}}`)
						}
					}))
					defer upstream.Close()
					s := &Server{store: store, models: upstream.Client(), cfg: Config{OpenAIModel: modelPro}}
					client := s.meteredModels(Task{UserID: "owner", Mode: mode})
					call := func() {
						t.Helper()
						body, _ := json.Marshal(map[string]any{"model": model, "stream": stream, "messages": []any{}})
						resp, err := client.Post(upstream.URL, "application/json", strings.NewReader(string(body)))
						if err != nil {
							t.Fatal(err)
						}
						if interrupted {
							_, _ = resp.Body.Read(make([]byte, 4))
						} else {
							_, _ = io.Copy(io.Discard, resp.Body)
						}
						_ = resp.Body.Close()
						_ = resp.Body.Close()
					}
					call()
					activity, err := store.readTokenActivity("owner", time.UTC, time.Now())
					if err != nil || activity.TotalTokens != 40 || activity.TotalRequests != 1 || activity.EstimatedTokens != 0 || activity.TodayTokens != 40 || activity.WeekTokens != 40 {
						t.Fatalf("raw metering: %+v %v", activity, err)
					}
					quota, _ := s.tokenUsage("owner")
					wantQuota := ceilQuotaUnits(40 * modelQuotaEighths(model, mode))
					if quota.Windows[0].Used != wantQuota {
						t.Fatalf("quota changed: %+v", quota)
					}
					failed = true
					call()
					activity, _ = store.readTokenActivity("owner", time.UTC, time.Now())
					if activity.TotalTokens != 40 || activity.TotalRequests != 1 {
						t.Fatal("failed request counted as activity")
					}
					failed, missing = false, true
					call()
					missing, interrupted = false, true
					call()
					activity, _ = store.readTokenActivity("owner", time.UTC, time.Now())
					if activity.TotalRequests != 3 || activity.TotalTokens <= 40 || activity.EstimatedTokens != activity.TotalTokens-40 {
						t.Fatalf("missing/interrupted usage was not estimated exactly once: %+v", activity)
					}
					other, _ := store.readTokenActivity("other", time.UTC, time.Now())
					if other.TotalTokens != 0 {
						t.Fatal("activity leaked between users")
					}
				})
			}
		}
	}
}

func TestTokenActivityPersistenceIdempotenceAndQuotaReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "activity.sqlite")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	seedUser(t, store, "owner")
	s := &Server{store: store}
	id, _, err := s.reserveTokens("owner", modelPro, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := store.settleTokens(id, 40); err != nil {
			t.Fatal(err)
		}
	}
	// Free model settlements use a call ID without a quota reservation.
	free := tokenActivityRecord{ID: "lite-call", UserID: "owner", Model: modelLite, Mode: taskModeCode, At: time.Now()}
	for i := 0; i < 2; i++ {
		if err := store.settleTokens("", 20, free); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec(`UPDATE account_token_usage SET total_used=0, pro_used=0; UPDATE account_short_token_usage SET total_used=0, pro_used=0`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	activity, err := store.readTokenActivity("owner", time.UTC, time.Now())
	if err != nil || activity.TotalTokens != 60 || activity.TotalRequests != 2 {
		t.Fatalf("history lost or duplicated: %+v %v", activity, err)
	}
	// Ledger errors must roll back quota settlement and retain the reservation.
	s.store = store
	id, _, err = s.reserveTokens("owner", modelPro, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`CREATE TRIGGER fail_activity BEFORE INSERT ON token_activity BEGIN SELECT RAISE(ABORT, 'test failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := store.settleTokens(id, 40); err == nil {
		t.Fatal("ledger failure did not abort settlement")
	}
	quota, err := s.tokenUsage("owner")
	if err != nil || quota.Windows[0].Used != 0 || quota.Windows[0].Reserved != 150 {
		t.Fatalf("failed settlement partially committed: %+v %v", quota, err)
	}
}

func TestTokenActivityLocalCalendarAndLifetime(t *testing.T) {
	for _, zone := range []string{"Asia/Singapore", "Asia/Kathmandu", "America/New_York", "America/Havana"} {
		t.Run(zone, func(t *testing.T) {
			store := openTestStore(t)
			seedUser(t, store, "owner")
			location, err := time.LoadLocation(zone)
			if err != nil {
				t.Fatal(err)
			}
			// New York's DST transition is on this Sunday; weeks start Monday.
			at := time.Date(2026, 11, 2, 12, 0, 0, 0, location)
			today := time.Date(2026, 11, 2, 0, 0, 0, 0, location)
			start := time.Date(2025, 12, 1, 0, 0, 0, 0, location)
			fixtures := []struct {
				at     time.Time
				tokens int64
			}{
				{start.Add(-time.Second), 100}, // Lifetime only.
				{start, 10},
				{today.Add(-time.Second), 20}, // Previous local day and week.
				{today, 30},
				{at.Add(time.Second), 500}, // Future records excluded.
			}
			for i, fixture := range fixtures {
				if err := store.settleTokens("", fixture.tokens, tokenActivityRecord{ID: string(rune('a' + i)), UserID: "owner", At: fixture.at}); err != nil {
					t.Fatal(err)
				}
			}
			activity, err := store.readTokenActivity("owner", location, at)
			if err != nil || activity.StartDate != "2025-12-01" || activity.EndDate != "2026-11-02" || activity.TodayTokens != 30 || activity.WeekTokens != 30 || activity.PeriodTokens != 60 || activity.TotalTokens != 160 || activity.TotalRequests != 4 {
				t.Fatalf("local boundaries: %+v %v", activity, err)
			}
			if activity.Days[0].Tokens != 10 || activity.Days[len(activity.Days)-2].Tokens != 20 || activity.Days[len(activity.Days)-1].Tokens != 30 {
				t.Fatal("usage assigned to the wrong local date")
			}
			for i, day := range activity.Days {
				if day.Date != time.Date(2025, 12, 1+i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly) {
					t.Fatal("calendar contains gaps across DST")
				}
			}
		})
	}
}

func TestTokenActivityUpgradeDoesNotInventHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	seedUser(t, store, "owner")
	if _, err := store.db.Exec(`DROP TABLE token_activity;
		INSERT INTO account_token_usage(user_id, total_used, pro_used, resets_at) VALUES ('owner', 100, 100, ?)`, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	activity, err := store.readTokenActivity("owner", time.UTC, time.Now())
	if err != nil || activity.TotalTokens != 0 || activity.TotalRequests != 0 || len(activity.Days) == 0 {
		t.Fatalf("upgrade invented history: %+v %v", activity, err)
	}
	quota, err := (&Server{store: store}).tokenUsage("owner")
	if err != nil || quota.Windows[0].Used != 150 {
		t.Fatalf("upgrade changed quota: %+v %v", quota, err)
	}
}

func TestTokenActivityAPIAuthenticationAndIsolation(t *testing.T) {
	f := newMessageConcurrencyFixture(t)
	if rec := request(f.handler, httptest.NewRequest("GET", "/api/usage/activity", nil)); rec.Code != 401 {
		t.Fatal("unauthenticated activity exposed")
	}
	owner := f.tasks[0].UserID
	if err := f.s.store.settleTokens("", 123, tokenActivityRecord{ID: "test", UserID: owner, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		cookie *http.Cookie
		want   int64
	}{{f.session, 123}, {f.other, 0}} {
		req := httptest.NewRequest("GET", "/api/usage/activity?timezone=Asia%2FSingapore&user_id="+owner, nil)
		req.AddCookie(tc.cookie)
		rec := request(f.handler, req)
		var activity tokenActivity
		if err := json.Unmarshal(rec.Body.Bytes(), &activity); err != nil || rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || activity.TotalTokens != tc.want || activity.Timezone != "Asia/Singapore" || len(activity.Days) == 0 {
			t.Fatalf("API result: %d %s %v", rec.Code, rec.Body.String(), err)
		}
	}
	req := httptest.NewRequest("GET", "/api/usage/activity?timezone=invalid", nil)
	req.AddCookie(f.session)
	if rec := request(f.handler, req); rec.Code != 400 {
		t.Fatalf("invalid timezone accepted: %d", rec.Code)
	}
}
