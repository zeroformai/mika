package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"mika/internal/protocol"
)

const (
	titleKeepMessages = 6
	titleMessageRunes = 400
	titleTotalRunes   = 1600
	titleMaxRunes     = 32
	titleSystemPrompt = "根据对话写一个标题，使用用户所用的语言。不超过 20 个字。不要引号，不要句号，不要解释，只输出标题。"
)

type titleCall struct {
	done  chan struct{}
	title string
	err   error
}

func cleanTitle(raw string) string {
	raw = firstLine(raw)
	raw = trimTitleDecor(raw)
	for _, prefix := range []string{"标题：", "标题:", "题目：", "题目:"} {
		if strings.HasPrefix(raw, prefix) {
			raw = strings.TrimSpace(strings.TrimPrefix(raw, prefix))
			break
		}
	}
	if len(raw) >= len("title:") && strings.EqualFold(raw[:len("title:")], "title:") {
		raw = strings.TrimSpace(raw[len("title:"):])
	}
	raw = trimTitleDecor(raw)
	raw = strings.Join(strings.Fields(raw), " ")
	raw = strings.TrimRight(raw, "。．.!！?？;；,，、… ")
	raw = clipRunes(raw, titleMaxRunes)
	raw = strings.TrimRight(raw, "。．.!！?？;；,，、… ")
	if raw == "" || raw == defaultTitle {
		return ""
	}
	return raw
}

func firstLine(raw string) string {
	raw = strings.TrimSpace(raw)
	if i := strings.IndexAny(raw, "\r\n"); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimSpace(raw)
}

func trimTitleDecor(raw string) string {
	return strings.Trim(raw, "\"'`「」『』“”‘’*_ \t")
}

func titleTranscript(events []protocol.Event) string {
	var lines []string
	for _, event := range events {
		var label string
		switch event.Type {
		case protocol.TypeUser:
			label = "用户"
		case protocol.TypeAssistant:
			label = "助手"
		default:
			continue
		}
		text := clipRunes(strings.Join(strings.Fields(event.Text), " "), titleMessageRunes)
		if text == "" {
			continue
		}
		lines = append(lines, label+"："+text)
	}
	if len(lines) > titleKeepMessages {
		tail := lines[len(lines)-(titleKeepMessages-1):]
		lines = append([]string{lines[0]}, tail...)
	}
	return clipRunes(strings.Join(lines, "\n"), titleTotalRunes)
}

func turnSettled(events []protocol.Event) bool {
	seenUser := false
	settled := false
	for _, event := range events {
		switch event.Type {
		case protocol.TypeUser:
			if strings.TrimSpace(event.Text) != "" {
				seenUser = true
				settled = false
			}
		case protocol.TypeDone, protocol.TypeError:
			settled = true
		}
	}
	return seenUser && settled
}

func clipRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

func completeTitle(ctx context.Context, client *http.Client, baseURL, apiKey, model, sessionID, transcript string) (string, error) {
	if client == nil {
		return "", errors.New("title model client is nil")
	}
	transcript = strings.TrimSpace(transcript)
	if transcript == "" {
		return "", errors.New("empty transcript")
	}
	payload := map[string]any{
		"model":  model,
		"stream": false,
		"messages": []map[string]string{
			{"role": "system", "content": titleSystemPrompt},
			{"role": "user", "content": transcript},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	endpoint := strings.TrimRight(baseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("User-Agent", "mika/1.0")
	// The title request is an auxiliary request for the same conversation, so it
	// reuses the task id as its routing session id.
	if id := strings.TrimSpace(sessionID); id != "" {
		req.Header.Set(opencodeSessionHeader, id)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		detail := clipRunes(strings.Join(strings.Fields(string(raw)), " "), 200)
		if detail != "" {
			return "", fmt.Errorf("title model returned %s: %s", resp.Status, detail)
		}
		return "", fmt.Errorf("title model returned %s", resp.Status)
	}
	var decoded struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return "", err
	}
	if len(decoded.Choices) == 0 {
		return "", errors.New("title model returned no choices")
	}
	title := cleanTitle(decoded.Choices[0].Message.Content)
	if title == "" {
		return "", errors.New("title model returned an empty title")
	}
	return title, nil
}

func (s *Server) ensureConversationTitle(ctx context.Context, id string) (string, error) {
	call := &titleCall{done: make(chan struct{})}
	actual, loaded := s.titleFlight.LoadOrStore(id, call)
	if loaded {
		existing := actual.(*titleCall)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-existing.done:
			return existing.title, existing.err
		}
	}
	defer func() {
		close(call.done)
		s.titleFlight.Delete(id)
	}()
	runCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	call.title, call.err = s.summarizeConversationTitle(runCtx, id)
	return call.title, call.err
}

func (s *Server) titleModel(id string, superMika bool) string {
	if s.taskChatModel(id, superMika) == modelLite {
		return modelLite
	}
	return s.cfg.accountDefaultChatModel(superMika)
}

func (s *Server) summarizeConversationTitle(ctx context.Context, id string) (string, error) {
	task, err := s.store.Get(id)
	if err != nil {
		return "", err
	}
	if !task.TitleAuto {
		return task.Title, nil
	}
	events, err := protocol.ReadJSONL(filepath.Join(s.workspace(id), ".mika", "events.jsonl"))
	if err != nil {
		return task.Title, err
	}
	if !turnSettled(events) {
		return task.Title, nil
	}
	member, err := s.store.superMikaMember(task.UserID)
	if err != nil || (task.Mode == taskModeNami && !member) {
		return task.Title, err
	}
	model := s.titleModel(id, member)
	provider := s.cfg.forModel(model)
	if strings.TrimSpace(provider.OpenAIAPIKey) == "" {
		return task.Title, nil
	}
	transcript := titleTranscript(events)
	if transcript == "" {
		return task.Title, nil
	}
	title, err := completeTitle(ctx, s.meteredModels(task), provider.OpenAIBaseURL, provider.OpenAIAPIKey, model, id, transcript)
	if err != nil {
		return task.Title, err
	}
	updated, err := s.store.SetAutoTitle(id, title)
	if err != nil {
		return task.Title, err
	}
	if !updated {
		current, getErr := s.store.Get(id)
		if getErr != nil {
			return task.Title, getErr
		}
		return current.Title, nil
	}
	return title, nil
}

func (s *Server) summarizeAfterTurn(id string, after int64) {
	waitCtx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	path := filepath.Join(s.workspace(id), ".mika", "events.jsonl")
	if err := waitForTurnEnd(waitCtx, path, after); err != nil {
		if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			log.Printf("title %s: %v", id, err)
		}
		return
	}
	if _, err := s.ensureConversationTitle(context.Background(), id); err != nil {
		log.Printf("title %s: %v", id, err)
	}
}

func waitForTurnEnd(ctx context.Context, path string, after int64) error {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	var cursor protocol.JSONLCursor
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ended, err := turnEndedAfter(path, after, &cursor)
		if err != nil {
			return err
		}
		if ended {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func turnEndedAfter(path string, after int64, cursor *protocol.JSONLCursor) (bool, error) {
	ended := false
	err := cursor.Scan(path, func(event protocol.Event) bool {
		ended = event.Seq > after && (event.Type == protocol.TypeDone || event.Type == protocol.TypeError)
		return !ended
	})
	return ended, err
}

func lastEventSeq(path string) int64 {
	var cursor protocol.JSONLCursor
	var max int64
	err := cursor.Scan(path, func(event protocol.Event) bool {
		if event.Seq > max {
			max = event.Seq
		}
		return true
	})
	if err != nil {
		return 0
	}
	return max
}
