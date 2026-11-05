package host

import (
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	authIPAttempts      = 30
	authAccountAttempts = 10
	authLimitEntries    = 4096
	authConcurrent      = 4
)

type authWindow struct {
	count   int
	expires time.Time
}

// Limits are shared by login, registration, and password changes. Do not trust
// forwarded client addresses: clients can supply them unless a proxy strips them.
type authLimiter struct {
	mu      sync.Mutex
	windows map[string]authWindow
	active  int
}

func (l *authLimiter) acquire(ip, email string, now time.Time) (func(), time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.windows == nil {
		l.windows = make(map[string]authWindow)
	}
	for key, window := range l.windows {
		if !window.expires.After(now) {
			delete(l.windows, key)
		}
	}
	limits := []struct {
		key    string
		max    int
		period time.Duration
	}{
		{"ip:" + ip, authIPAttempts, time.Minute},
		{"account:" + sessionKey(normalizeEmail(email)), authAccountAttempts, 15 * time.Minute},
	}
	var retry time.Duration
	missing := 0
	for _, limit := range limits {
		window, exists := l.windows[limit.key]
		if !exists {
			missing++
		}
		if window.count >= limit.max && window.expires.Sub(now) > retry {
			retry = window.expires.Sub(now)
		}
	}
	if retry > 0 {
		return nil, retry
	}
	if len(l.windows)+missing > authLimitEntries {
		// Fail closed under key flooding instead of evicting active limits.
		retry = 15 * time.Minute
		for _, window := range l.windows {
			if remaining := window.expires.Sub(now); remaining < retry {
				retry = remaining
			}
		}
		return nil, retry
	}
	if l.active >= authConcurrent {
		return nil, time.Second
	}
	for _, limit := range limits {
		window := l.windows[limit.key]
		if window.count == 0 {
			window.expires = now.Add(limit.period)
		}
		window.count++
		l.windows[limit.key] = window
	}
	l.active++
	return sync.OnceFunc(func() {
		l.mu.Lock()
		l.active--
		l.mu.Unlock()
	}), 0
}

func (s *Server) beginAuth(w http.ResponseWriter, r *http.Request, email string) (func(), bool) {
	ip := authClientIP(r)
	release, retry := s.authLimits.acquire(ip, email, time.Now())
	if retry > 0 {
		seconds := int64((retry + time.Second - 1) / time.Second)
		w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
		writeAuthMessage(w, http.StatusTooManyRequests, "请求过于频繁，请稍后重试")
		return nil, false
	}
	return release, true
}
