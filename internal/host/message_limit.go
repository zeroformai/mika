package host

import (
	"context"
	"hash/fnv"
	"net/http"
	"sync"
	"time"
)

const messageConcurrentLimit = 3

// Serialize admission through forwarding so simultaneous requests cannot all
// observe the same free slot. Fixed lock stripes keep memory bounded.
type messageLimiter struct {
	locks [64]sync.Mutex
}

func (l *messageLimiter) lock(userID string) func() {
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(userID))
	lock := &l.locks[hash.Sum32()%uint32(len(l.locks))]
	lock.Lock()
	return lock.Unlock
}

func (s *Server) allowMessage(w http.ResponseWriter, r *http.Request, target Task) bool {
	if !s.cfg.CaptchaEnabled {
		return true
	}
	tasks, err := s.store.ListByUser(target.UserID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法读取任务状态，请稍后重试"})
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	concurrent := 0
	for _, task := range tasks {
		if task.ID == target.ID || task.Status != "running" || task.HostPort == 0 {
			continue
		}
		busy, err := s.agentBusy(ctx, task)
		// An unresponsive running task must not create a free concurrency slot.
		if busy || err != nil {
			concurrent++
		}
		if concurrent >= messageConcurrentLimit {
			break
		}
	}
	if concurrent < messageConcurrentLimit {
		return true
	}
	tokens := r.Header.Values("X-Captcha-Token")
	if len(tokens) == 1 {
		code, message := s.consumeCaptcha(r, tokens[0], "message")
		if code == http.StatusOK {
			return true
		}
		if code == http.StatusServiceUnavailable {
			writeJSON(w, code, map[string]string{"error": message})
			return false
		}
	}
	writeJSON(w, http.StatusTooManyRequests, map[string]string{
		"code": "captcha_required", "error": "同时执行的任务将超过 3 个，请完成安全验证后继续", "action": "message",
	})
	return false
}
