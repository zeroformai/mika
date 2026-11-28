package host

import (
	"database/sql"
	"net/http"
	"time"
	_ "time/tzdata" // Keep browser IANA time zones available on Windows hosts.
)

type tokenActivityRecord struct {
	ID, UserID, Model, Mode string
	At                      time.Time
	Estimated               bool
}

func insertTokenActivity(tx *sql.Tx, record tokenActivityRecord, tokens int64) error {
	_, err := tx.Exec(`INSERT INTO token_activity(id, user_id, model, mode, tokens, estimated, occurred_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`,
		record.ID, record.UserID, record.Model, record.Mode, tokens, record.Estimated, record.At.Unix())
	return err
}

type tokenActivityDay struct {
	Date            string `json:"date"`
	Tokens          int64  `json:"tokens"`
	Requests        int64  `json:"requests"`
	EstimatedTokens int64  `json:"estimated_tokens"`
}

type tokenActivity struct {
	ServerNow       time.Time          `json:"server_now"`
	Timezone        string             `json:"timezone"`
	StartDate       string             `json:"start_date"`
	EndDate         string             `json:"end_date"`
	TodayTokens     int64              `json:"today_tokens"`
	WeekTokens      int64              `json:"week_tokens"`
	PeriodTokens    int64              `json:"period_tokens"`
	TotalTokens     int64              `json:"total_tokens"`
	TotalRequests   int64              `json:"total_requests"`
	EstimatedTokens int64              `json:"estimated_tokens"`
	Days            []tokenActivityDay `json:"days"`
}

// Activity stores raw input + output tokens, independently of quota prices and
// resets. Old quota counters cannot reconstruct dates and are never backfilled.
func (s *Store) readTokenActivity(userID string, location *time.Location, at time.Time) (tokenActivity, error) {
	local := at.In(location)
	// Iterate civil dates in UTC: in some IANA zones DST skips or repeats
	// midnight, so adding local days could duplicate or skip calendar labels.
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	start := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -11, 0)
	week := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
	result := tokenActivity{
		ServerNow: at.UTC(), Timezone: location.String(),
		StartDate: start.Format(time.DateOnly), EndDate: today.Format(time.DateOnly),
		Days: make([]tokenActivityDay, 0, 366),
	}
	byDate := make(map[string]int)
	for day := start; !day.After(today); day = day.AddDate(0, 0, 1) {
		key := day.Format(time.DateOnly)
		byDate[key] = len(result.Days)
		result.Days = append(result.Days, tokenActivityDay{Date: key})
	}
	tx, err := s.db.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	if err := tx.QueryRow(`SELECT coalesce(sum(tokens),0), count(*), coalesce(sum(CASE WHEN estimated = 1 THEN tokens ELSE 0 END),0)
		FROM token_activity WHERE user_id = ? AND occurred_at <= ?`, userID, at.Unix()).Scan(
		&result.TotalTokens, &result.TotalRequests, &result.EstimatedTokens); err != nil {
		return result, err
	}
	// Group identical timestamps in SQL, then apply IANA rules in Go so DST and
	// fractional UTC offsets use the user's actual calendar boundaries. Read a
	// padded lower bound and filter civil dates below to include midnight shifts.
	rows, err := tx.Query(`SELECT occurred_at, sum(tokens), count(*), sum(CASE WHEN estimated = 1 THEN tokens ELSE 0 END)
		FROM token_activity WHERE user_id = ? AND occurred_at >= ? AND occurred_at <= ? GROUP BY occurred_at`, userID, start.Add(-24*time.Hour).Unix(), at.Unix())
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var stamp, tokens, requests, estimated int64
		if err := rows.Scan(&stamp, &tokens, &requests, &estimated); err != nil {
			return result, err
		}
		key := time.Unix(stamp, 0).In(location).Format(time.DateOnly)
		if index, ok := byDate[key]; ok {
			day := &result.Days[index]
			day.Tokens += tokens
			day.Requests += requests
			day.EstimatedTokens += estimated
			result.PeriodTokens += tokens
			if key == result.EndDate {
				result.TodayTokens += tokens
			}
			if key >= week.Format(time.DateOnly) {
				result.WeekTokens += tokens
			}
		}
	}
	return result, rows.Err()
}

func (s *Server) usageActivity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	zone := r.URL.Query().Get("timezone")
	if zone == "" {
		zone = "UTC"
	}
	if len(zone) > 100 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "统计时区无效"})
		return
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "统计时区无效"})
		return
	}
	user, _ := currentUser(r)
	activity, err := s.store.readTokenActivity(user.ID, location, time.Now())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法读取 Token 活动，请稍后重试"})
		return
	}
	writeJSON(w, http.StatusOK, activity)
}
