package host

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	quotaWeek               = 7 * 24 * time.Hour
	defaultWeeklyTokenLimit = 30_000_000
	ultraQuotaEighths       = 16
)

type usageWindow struct {
	Kind             string     `json:"kind"`
	Limit            int64      `json:"limit"`
	Used             int64      `json:"used"`
	Reserved         int64      `json:"reserved"`
	RemainingPercent int        `json:"remaining_percent"`
	ResetsAt         *time.Time `json:"resets_at"`
}

type accountUsage struct {
	ServerNow time.Time     `json:"server_now"`
	Windows   []usageWindow `json:"windows"`
}

func (s *Server) quotaWindows(tx *sql.Tx, userID string) ([]usageWindow, error) {
	var superMika bool
	if err := tx.QueryRow(superMikaQuery, userID).Scan(&superMika); err != nil {
		return nil, err
	}
	total := s.cfg.WeeklyTokenLimit
	if total <= 0 {
		total = defaultWeeklyTokenLimit
	}
	if superMika {
		return []usageWindow{{Kind: "weekly", Limit: total + min(total, math.MaxInt64-total)}}, nil
	}
	return []usageWindow{{Kind: "weekly", Limit: total}, {Kind: "five_hour", Limit: max(int64(1), total/4)}}, nil
}

// Preserve the first code discount in quarters and additional discounts in eighths.
// The eighths ledger also discounts current Ultra and historical Astra calls from the
// historical raw-counter formula.
// Existing charges and reservations retain their original rates; round only the sum.
func weightedTokens(total, pro, ultra, discountQuarters, discountEighths int64) int64 {
	return ceilQuotaUnits(total*8 + pro*4 + ultra*32 - discountQuarters*2 - discountEighths)
}

func ceilQuotaUnits(eighths int64) int64 {
	return eighths/8 + (eighths%8+7)/8
}

func modelQuotaEighths(model, mode string) int64 {
	if model == modelLite {
		return 0
	}
	rate := int64(8)
	if model == modelPro {
		rate = 12
	} else if model == modelUltra {
		rate = ultraQuotaEighths
	}
	if mode == taskModeCode {
		rate /= 4
	}
	return rate
}

func readTokenUsage(tx *sql.Tx, userID string, windows []usageWindow, at time.Time) (accountUsage, error) {
	const reservedUnits = `(tokens * CASE WHEN astra_rate_eighths > 0 THEN astra_rate_eighths
		ELSE (CASE WHEN ultra = 2 THEN 16 WHEN ultra = 1 THEN 40 WHEN pro = 1 THEN 12 ELSE 8 END) /
			(CASE WHEN code = 2 THEN 4 WHEN code = 1 THEN 2 ELSE 1 END) END + 7) / 8`
	usage := accountUsage{ServerNow: at.UTC(), Windows: windows}
	for i := range usage.Windows {
		window := &usage.Windows[i]
		var total, pro, ultra, discount, extraDiscount, resets int64
		query := `SELECT total_used, pro_used, ultra_used, code_discount_quarters, code_discount_eighths, resets_at FROM account_token_usage WHERE user_id = ?`
		reservedQuery := `SELECT coalesce(sum(` + reservedUnits + `), 0)
			FROM token_reservations WHERE user_id = ? AND resets_at = ? AND expires_at > ?`
		if window.Kind == "five_hour" {
			query = `SELECT total_used, pro_used, ultra_used, code_discount_quarters, code_discount_eighths, resets_at FROM account_short_token_usage WHERE user_id = ?`
			reservedQuery = `SELECT coalesce(sum(` + reservedUnits + `), 0)
				FROM token_reservations r JOIN short_token_reservations s ON s.reservation_id = r.id
				WHERE r.user_id = ? AND s.resets_at = ? AND r.expires_at > ?`
		}
		err := tx.QueryRow(query, userID).Scan(&total, &pro, &ultra, &discount, &extraDiscount, &resets)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return usage, err
		}
		if resets > at.Unix() {
			resetTime := time.Unix(resets, 0).UTC()
			window.Used, window.ResetsAt = weightedTokens(total, pro, ultra, discount, extraDiscount), &resetTime
			if err := tx.QueryRow(reservedQuery, userID, resets, at.Unix()).Scan(&window.Reserved); err != nil {
				return usage, err
			}
		}
		// Display settled usage only. Reservations still gate admission, but
		// releasing an unused budget must not make the percentage bounce back.
		remaining := max(int64(0), window.Limit-window.Used)
		window.RemainingPercent = int(float64(remaining) / float64(window.Limit) * 100)
	}
	return usage, nil
}

func (s *Server) tokenUsage(userID string) (accountUsage, error) {
	tx, err := s.store.db.Begin()
	if err != nil {
		return accountUsage{}, err
	}
	defer tx.Rollback()
	windows, err := s.quotaWindows(tx, userID)
	if err != nil {
		return accountUsage{}, err
	}
	return readTokenUsage(tx, userID, windows, time.Now())
}

func (s *Server) usage(w http.ResponseWriter, r *http.Request) {
	user, _ := currentUser(r)
	w.Header().Set("Cache-Control", "no-store")
	usage, err := s.tokenUsage(user.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法读取使用情况，请稍后重试"})
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

type tokenQuotaError struct {
	usage accountUsage
	kind  string
}

func (e *tokenQuotaError) Error() string {
	if e.kind == "five_hour" {
		return "5 小时使用额度不足，请在「设置 → 使用情况」查看重置时间。"
	}
	return "每周总使用额度不足，请在「设置 → 使用情况」查看重置时间。"
}

// If both periods block a request, report the later reset: both need enough
// allowance before the request can be retried.
func quotaErrorFor(usage accountUsage, required int64) *tokenQuotaError {
	var blocked *usageWindow
	for i := range usage.Windows {
		window := &usage.Windows[i]
		if window.Limit-window.Used-window.Reserved >= required {
			continue
		}
		if blocked == nil || (window.ResetsAt != nil && (blocked.ResetsAt == nil || window.ResetsAt.After(*blocked.ResetsAt))) {
			blocked = window
		}
	}
	if blocked == nil {
		return nil
	}
	return &tokenQuotaError{usage: usage, kind: blocked.Kind}
}

func writeTokenQuotaError(w http.ResponseWriter, err *tokenQuotaError) {
	w.Header().Set("Cache-Control", "no-store")
	window := err.usage.Windows[0]
	for _, item := range err.usage.Windows {
		if item.Kind == err.kind {
			window = item
		}
	}
	if window.ResetsAt != nil {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(time.Until(*window.ResetsAt).Seconds())+1)))
	}
	writeJSON(w, http.StatusTooManyRequests, map[string]any{"code": "quota_exceeded", "error": err.Error(), "blocked_kind": window.Kind, "usage": err.usage})
}

func (s *Server) allowTokenQuota(w http.ResponseWriter, userID, model string) bool {
	if model == modelLite {
		return true
	}
	usage, err := s.tokenUsage(userID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法检查使用额度，请稍后重试"})
		return false
	}
	if quotaErr := quotaErrorFor(usage, 1); quotaErr != nil {
		writeTokenQuotaError(w, quotaErr)
		return false
	}
	return true
}

// Each upstream call reserves an input bound plus its maximum output. This
// prevents simultaneous calls from spending the same remaining allowance.
func (s *Server) reserveTokens(userID string, model string, input, output int64, modes ...string) (string, int64, error) {
	mode := taskModeWork
	if len(modes) > 0 {
		mode = modes[0]
	}
	rate := modelQuotaEighths(model, mode)
	if rate == 0 {
		// Free calls neither reserve allowance nor start quota reset timers.
		return "", output, nil
	}
	// Persist the price version: 0 = work, 1 = legacy half-price code,
	// 2 = quarter-price code. Responses settle at their reserved rate.
	codeRate := 0
	if mode == taskModeCode {
		codeRate = 2
	}
	// Ultra price version: 0 = other models, 1 = legacy 5x, 2 = current 2x.
	ultraRate := 0
	if model == modelUltra {
		ultraRate = 2
	}
	tx, err := s.store.db.Begin()
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()
	at := time.Now()
	if _, err = tx.Exec(`DELETE FROM token_reservations WHERE expires_at <= ?`, at.Unix()); err != nil {
		return "", 0, err
	}
	windows, err := s.quotaWindows(tx, userID)
	if err != nil {
		return "", 0, err
	}
	usage, err := readTokenUsage(tx, userID, windows, at)
	if err != nil {
		return "", 0, err
	}
	available := usage.Windows[0].Limit - usage.Windows[0].Used - usage.Windows[0].Reserved
	for _, window := range usage.Windows[1:] {
		remaining := window.Limit - window.Used - window.Reserved
		if remaining < available {
			available = remaining
		}
	}
	required := ceilQuotaUnits((input + 1) * rate)
	// Convert quota units to raw tokens before capping output, rounding down.
	available = available/rate*8 + available%rate*8/rate
	if quotaErr := quotaErrorFor(usage, required); quotaErr != nil {
		return "", 0, quotaErr
	}
	output = min(output, available-input)
	for i := range usage.Windows {
		window := &usage.Windows[i]
		if window.ResetsAt != nil {
			continue
		}
		duration := quotaWeek
		query := `INSERT INTO account_token_usage(user_id, total_used, pro_used, resets_at) VALUES (?, 0, 0, ?)
			ON CONFLICT(user_id) DO UPDATE SET total_used = 0, pro_used = 0, ultra_used = 0, code_discount_quarters = 0, code_discount_eighths = 0, resets_at = excluded.resets_at`
		if window.Kind == "five_hour" {
			duration = 5 * time.Hour
			query = `INSERT INTO account_short_token_usage(user_id, total_used, pro_used, resets_at) VALUES (?, 0, 0, ?)
				ON CONFLICT(user_id) DO UPDATE SET total_used = 0, pro_used = 0, ultra_used = 0, code_discount_quarters = 0, code_discount_eighths = 0, resets_at = excluded.resets_at`
		}
		resetTime := time.Unix(at.Unix()+int64(duration/time.Second), 0).UTC()
		window.ResetsAt = &resetTime
		_, err = tx.Exec(query, userID, resetTime.Unix())
		if err != nil {
			return "", 0, err
		}
	}
	id, err := randomHex(16)
	if err != nil {
		return "", 0, err
	}
	_, err = tx.Exec(`INSERT INTO token_reservations(id, user_id, tokens, pro, ultra, code, resets_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, userID, input+output, model == modelPro, ultraRate, codeRate, usage.Windows[0].ResetsAt.Unix(), at.Add(6*time.Minute).Unix())
	if err != nil {
		return "", 0, err
	}
	if len(usage.Windows) > 1 {
		if _, err = tx.Exec(`INSERT INTO short_token_reservations(reservation_id, resets_at) VALUES (?, ?)`, id, usage.Windows[1].ResetsAt.Unix()); err != nil {
			return "", 0, err
		}
	}
	return id, output, tx.Commit()
}

func (s *Store) settleTokens(id string, tokens int64, records ...tokenActivityRecord) error {
	if id == "" && len(records) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	record := tokenActivityRecord{ID: id, At: time.Now(), Mode: taskModeWork}
	if len(records) > 0 {
		record = records[0]
	}
	if id != "" {
		var pro, ultra, code, astraRate int
		err := tx.QueryRow(`SELECT user_id, pro, ultra, code, astra_rate_eighths FROM token_reservations WHERE id = ?`, id).Scan(&record.UserID, &pro, &ultra, &code, &astraRate)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // A repeated settlement must not count the same call twice.
		}
		if err != nil {
			return err
		}
		record.ID = id
		if len(records) == 0 {
			record.Model = modelPro
			if astraRate > 0 {
				record.Model = retiredModelAstra
			} else if ultra != 0 {
				record.Model = modelUltra
			} else if pro == 0 {
				record.Model = "legacy"
			}
			if code != 0 {
				record.Mode = taskModeCode
			}
		}
	}
	if tokens > 0 {
		if err := insertTokenActivity(tx, record, tokens); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`UPDATE account_short_token_usage SET total_used = total_used + ?,
		pro_used = pro_used + CASE WHEN (SELECT pro FROM token_reservations WHERE id = ?) = 1 THEN ? ELSE 0 END,
		ultra_used = ultra_used + CASE WHEN (SELECT ultra FROM token_reservations WHERE id = ?) IN (1, 2) THEN ? ELSE 0 END,
		code_discount_quarters = code_discount_quarters + coalesce((SELECT CASE WHEN astra_rate_eighths = 0 AND code IN (1, 2) THEN ? * (CASE WHEN ultra = 2 THEN 4 WHEN ultra = 1 THEN 10 WHEN pro = 1 THEN 3 ELSE 2 END) ELSE 0 END FROM token_reservations WHERE id = ?), 0),
		code_discount_eighths = code_discount_eighths + coalesce((SELECT ? * (CASE WHEN astra_rate_eighths > 0 THEN 8 - astra_rate_eighths
			ELSE (CASE WHEN ultra = 2 THEN 24 ELSE 0 END) + (CASE WHEN code = 2 THEN (CASE WHEN ultra = 2 THEN 4 WHEN ultra = 1 THEN 10 WHEN pro = 1 THEN 3 ELSE 2 END) ELSE 0 END) END) FROM token_reservations WHERE id = ?), 0)
		WHERE (user_id, resets_at) = (SELECT r.user_id, s.resets_at FROM token_reservations r
			JOIN short_token_reservations s ON s.reservation_id = r.id WHERE r.id = ?)`, tokens, id, tokens, id, tokens, tokens, id, tokens, id, id)
	if err != nil {
		return err
	}
	// Store raw usage; readTokenUsage applies the model multipliers to the
	// accumulated counters so fractional units are not rounded on every response.
	_, err = tx.Exec(`UPDATE account_token_usage SET total_used = total_used + ?,
		pro_used = pro_used + CASE WHEN (SELECT pro FROM token_reservations WHERE id = ?) = 1 THEN ? ELSE 0 END,
		ultra_used = ultra_used + CASE WHEN (SELECT ultra FROM token_reservations WHERE id = ?) IN (1, 2) THEN ? ELSE 0 END,
		code_discount_quarters = code_discount_quarters + coalesce((SELECT CASE WHEN astra_rate_eighths = 0 AND code IN (1, 2) THEN ? * (CASE WHEN ultra = 2 THEN 4 WHEN ultra = 1 THEN 10 WHEN pro = 1 THEN 3 ELSE 2 END) ELSE 0 END FROM token_reservations WHERE id = ?), 0),
		code_discount_eighths = code_discount_eighths + coalesce((SELECT ? * (CASE WHEN astra_rate_eighths > 0 THEN 8 - astra_rate_eighths
			ELSE (CASE WHEN ultra = 2 THEN 24 ELSE 0 END) + (CASE WHEN code = 2 THEN (CASE WHEN ultra = 2 THEN 4 WHEN ultra = 1 THEN 10 WHEN pro = 1 THEN 3 ELSE 2 END) ELSE 0 END) END) FROM token_reservations WHERE id = ?), 0)
		WHERE (user_id, resets_at) = (SELECT user_id, resets_at FROM token_reservations WHERE id = ?)`, tokens, id, tokens, id, tokens, tokens, id, tokens, id, id)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM token_reservations WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

type quotaTransport struct {
	server *Server
	task   Task
	base   http.RoundTripper
}

func (s *Server) meteredModels(task Task) *http.Client {
	client := *s.models
	if client.Timeout <= 0 || client.Timeout > 5*time.Minute {
		client.Timeout = 5 * time.Minute
	}
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	client.Transport = &quotaTransport{server: s, task: task, base: base}
	return &client
}

func (t *quotaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body == nil {
		return nil, errors.New("模型请求内容不能为空")
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, (8<<20)+1))
	_ = req.Body.Close()
	if err != nil || len(raw) > 8<<20 {
		return nil, errors.New("模型请求过大或读取失败")
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return nil, errors.New("模型请求格式不正确")
	}
	var model string
	_ = json.Unmarshal(payload["model"], &model)
	if !allowedChatModel(model) && model != t.server.cfg.OpenAIModel {
		return nil, errors.New("不支持的模型")
	}
	var streaming bool
	_ = json.Unmarshal(payload["stream"], &streaming)
	if streaming {
		options := map[string]any{}
		_ = json.Unmarshal(payload["stream_options"], &options)
		if options == nil {
			options = map[string]any{}
		}
		options["include_usage"] = true
		payload["stream_options"], _ = json.Marshal(options)
	}
	output := int64(32_768)
	outputKey := "max_tokens"
	if _, ok := payload["max_completion_tokens"]; ok {
		outputKey = "max_completion_tokens"
	}
	if limitRaw, ok := payload[outputKey]; ok {
		if err := json.Unmarshal(limitRaw, &output); err != nil || output <= 0 {
			return nil, errors.New("模型输出 Token 上限不正确")
		}
	}
	// JSON byte length conservatively bounds text input tokens and framing.
	input := int64(len(raw)) + 1024
	id, output, err := t.server.reserveTokens(t.task.UserID, model, input, output, t.task.Mode)
	if err != nil {
		return nil, err
	}
	activityID := id
	if activityID == "" {
		activityID, err = randomHex(16)
		if err != nil {
			return nil, err
		}
	}
	record := tokenActivityRecord{ID: activityID, UserID: t.task.UserID, Model: model, Mode: t.task.Mode}
	settle := func(tokens int64, estimated bool) {
		record.At, record.Estimated = time.Now(), estimated
		if err := t.server.store.settleTokens(id, max(int64(0), tokens), record); err != nil {
			log.Printf("记录 Token 用量失败: %v", err)
		}
	}
	payload[outputKey], _ = json.Marshal(output)
	body, err := json.Marshal(payload)
	if err != nil {
		settle(0, false)
		return nil, err
	}
	forward := req.Clone(req.Context())
	forward.Body, forward.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	forward.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	resp, err := t.base.RoundTrip(forward)
	if err != nil {
		settle(0, false)
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		settle(0, false)
		return resp, nil
	}
	resp.Body = &tokenUsageBody{ReadCloser: resp.Body, sse: strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream"), input: input, output: output, settle: settle}
	return resp, nil
}

// Observe the original response without delaying streaming or changing bytes.
// Repeated cumulative usage frames are counted once, including cached input.
type tokenUsageBody struct {
	io.ReadCloser
	sse           bool
	buffer        []byte
	discardLine   bool
	input, output int64
	bytes         int64
	tokens        int64
	hasUsage      bool
	settle        func(int64, bool)
	once          sync.Once
}

func (b *tokenUsageBody) observe(raw []byte) {
	var payload struct {
		Usage *struct {
			Total      int64 `json:"total_tokens"`
			Prompt     int64 `json:"prompt_tokens"`
			Completion int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &payload) == nil && payload.Usage != nil {
		u := payload.Usage
		if u.Total < 0 || u.Prompt < 0 || u.Completion < 0 || u.Prompt > 1<<40 || u.Completion > 1<<40 || u.Total > 1<<40 {
			return
		}
		if u.Total == 0 && u.Prompt+u.Completion == 0 {
			return
		}
		b.hasUsage = true
		b.tokens = max(b.tokens, u.Total, u.Prompt+u.Completion)
	}
}

func (b *tokenUsageBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.bytes += int64(n)
	if b.sse {
		for _, ch := range p[:n] {
			if ch == '\n' {
				if !b.discardLine && bytes.HasPrefix(b.buffer, []byte("data:")) {
					b.observe(bytes.TrimSpace(b.buffer[5:]))
				}
				b.buffer, b.discardLine = b.buffer[:0], false
			} else if !b.discardLine {
				if len(b.buffer) >= 4<<20 {
					b.buffer, b.discardLine = b.buffer[:0], true
				} else {
					b.buffer = append(b.buffer, ch)
				}
			}
		}
	} else if len(b.buffer)+n <= 8<<20 && !b.discardLine {
		b.buffer = append(b.buffer, p[:n]...)
	} else {
		b.buffer, b.discardLine = nil, true
	}
	if err != nil {
		b.finish()
	}
	return n, err
}

func (b *tokenUsageBody) finish() {
	b.once.Do(func() {
		if b.sse && !b.discardLine && bytes.HasPrefix(b.buffer, []byte("data:")) {
			b.observe(bytes.TrimSpace(b.buffer[5:]))
		} else if !b.sse && !b.discardLine {
			b.observe(b.buffer)
		}
		if !b.hasUsage {
			// Missing usage or interrupted streams must not become free calls.
			b.tokens = b.input + min(b.output, b.bytes)
		}
		b.settle(b.tokens, !b.hasUsage)
	})
}

func (b *tokenUsageBody) Close() error {
	err := b.ReadCloser.Close()
	b.finish()
	return err
}
