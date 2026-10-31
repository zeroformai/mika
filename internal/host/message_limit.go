package host

import (
	"net/http"
	"sync"
	"time"
)

const (
	messageBurstWindow = 10 * time.Second
	messageBurstLimit  = 5
	messageWindow      = time.Minute
	messageLimit       = 20
	messageLimitIdle   = 30 * time.Minute
	messageLimitUsers  = 4096
)

type messageWindowState struct {
	sent      []time.Time
	last      time.Time
	challenge bool
}

// One quota per account across tasks, sessions, and browser tabs.
type messageLimiter struct {
	mu      sync.Mutex
	windows map[string]messageWindowState
}

func (l *messageLimiter) allow(userID string, now time.Time, verified bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.windows == nil {
		l.windows = make(map[string]messageWindowState)
	}
	entry, exists := l.windows[userID]
	if !exists && len(l.windows) >= messageLimitUsers {
		for key, window := range l.windows {
			if now.Sub(window.last) >= messageLimitIdle {
				delete(l.windows, key)
			}
		}
		// At capacity, require a proof for each new account without growing memory.
		if len(l.windows) >= messageLimitUsers {
			return verified
		}
	}
	if verified || now.Sub(entry.last) >= messageLimitIdle {
		entry = messageWindowState{}
	}
	entry.last = now
	first := 0
	for first < len(entry.sent) && now.Sub(entry.sent[first]) >= messageWindow {
		first++
	}
	entry.sent = entry.sent[first:]
	burst := 0
	for _, sent := range entry.sent {
		if now.Sub(sent) < messageBurstWindow {
			burst++
		}
	}
	entry.challenge = entry.challenge || burst >= messageBurstLimit || len(entry.sent) >= messageLimit
	if !entry.challenge {
		entry.sent = append(entry.sent, now)
	}
	l.windows[userID] = entry
	return !entry.challenge
}

func (s *Server) allowMessage(w http.ResponseWriter, r *http.Request, userID string) bool {
	if !s.cfg.CaptchaEnabled || s.messageLimits.allow(userID, time.Now(), false) {
		return true
	}
	tokens := r.Header.Values("X-Captcha-Token")
	if len(tokens) == 1 {
		code, message := s.consumeCaptcha(r, tokens[0], "message")
		if code == http.StatusOK {
			s.messageLimits.allow(userID, time.Now(), true)
			return true
		}
		if code == http.StatusServiceUnavailable {
			writeJSON(w, code, map[string]string{"error": message})
			return false
		}
	}
	writeJSON(w, http.StatusTooManyRequests, map[string]string{
		"code": "captcha_required", "error": "消息发送过于频繁，请完成安全验证后继续", "action": "message",
	})
	return false
}
