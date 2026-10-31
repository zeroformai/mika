package host

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMessageLimiterWindowsAndIsolation(t *testing.T) {
	start := time.Now()
	var l messageLimiter
	for i := 0; i < messageBurstLimit; i++ {
		if !l.allow("a", start, false) {
			t.Fatal("ordinary burst rejected")
		}
	}
	if l.allow("a", start, false) || !l.allow("b", start, false) {
		t.Fatal("burst limit or account isolation failed")
	}
	if l.allow("a", start.Add(2*time.Minute), false) {
		t.Fatal("challenge bypassed by waiting for the rate window")
	}
	if !l.allow("a", start.Add(2*time.Minute), true) {
		t.Fatal("verified message rejected")
	}
	for i := 1; i < messageBurstLimit; i++ {
		if !l.allow("a", start.Add(2*time.Minute), false) {
			t.Fatal("proof did not reset quota")
		}
	}
	if l.allow("a", start.Add(2*time.Minute), false) {
		t.Fatal("proof provided unlimited exemption")
	}
	if !l.allow("a", start.Add(2*time.Minute+messageLimitIdle), false) {
		t.Fatal("idle account did not expire")
	}

	l = messageLimiter{}
	for i := 0; i < messageLimit; i++ {
		if !l.allow("a", start.Add(time.Duration(i)*2500*time.Millisecond), false) {
			t.Fatalf("normal paced send %d rejected", i)
		}
	}
	if l.allow("a", start.Add(50*time.Second), false) {
		t.Fatal("minute quota bypassed")
	}
	l = messageLimiter{}
	for i := 0; i < 50; i++ {
		if !l.allow("a", start.Add(time.Duration(i)*3*time.Second), false) {
			t.Fatalf("expired sends kept in sliding window at %d", i)
		}
	}
}

func TestMessageLimiterConcurrentAndBounded(t *testing.T) {
	var l messageLimiter
	var accepted atomic.Int32
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.allow("a", start, false) {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != messageBurstLimit {
		t.Fatalf("concurrent sends admitted: %d", accepted.Load())
	}
	for i := 0; i < messageLimitUsers; i++ {
		l.allow(fmt.Sprint(i), start, false)
	}
	if len(l.windows) != messageLimitUsers || l.allow("new", start, false) || !l.allow("new", start, true) {
		t.Fatal("capacity must remain bounded and require proof")
	}
	if !l.allow("new", start.Add(messageLimitIdle), false) || len(l.windows) != 1 {
		t.Fatal("idle windows not reclaimed")
	}
}

func TestMessageCaptchaGatesPersistenceAndForwarding(t *testing.T) {
	s, handler := securityServer(t)
	user := securityAccount(t, s, "sender@example.com", "test-password")
	otherUser := securityAccount(t, s, "other@example.com", "test-password")
	forwarded := 0
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded++
		if r.URL.Path != "/message" || r.Header.Get("X-Captcha-Token") != "" {
			t.Error("unexpected forwarding or CAPTCHA token leaked to agent")
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer agent.Close()
	_, portText, _ := net.SplitHostPort(agent.Listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	s.quick = agent.Client()
	var tasks []Task
	for _, userID := range []string{user.ID, user.ID, otherUser.ID} {
		task, err := s.store.Insert(userID, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.store.SetContainer(task.ID, "test-container", "running", port); err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task)
	}
	session := securitySession(t, s, user)
	other := securitySession(t, s, otherUser)
	s.cfg.CaptchaEnabled = true
	verifyCalls := 0
	used := false
	verifier := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verifyCalls++
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.URL.Path != "/captcha/v1/siteverify" || r.Header.Get("Authorization") != "Bearer secret" || body["action"] != "message" || body["ip"] != "192.0.2.1" {
			t.Errorf("incorrect private verification: %v", body)
		}
		valid := body["token"] == strings.Repeat("a", 64) && !used
		if valid {
			used = true
		}
		writeJSON(w, http.StatusOK, map[string]bool{"success": valid})
	}))
	defer verifier.Close()
	s.captcha = &captchaService{url: verifier.URL, secret: "secret", client: verifier.Client()}
	post := func(task Task, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/tasks/"+task.ID+"/messages", strings.NewReader(`{"content":"hello"}`))
		req.AddCookie(session)
		if token != "" {
			req.Header.Set("X-Captcha-Token", token)
		}
		return request(handler, req)
	}
	for i := 0; i < messageBurstLimit; i++ {
		if rec := post(tasks[0], ""); rec.Code != http.StatusAccepted {
			t.Fatalf("normal send: %d %s", rec.Code, rec.Body.String())
		}
	}
	for _, token := range []string{"", "invalid", strings.Repeat("b", 64)} {
		if rec := post(tasks[1], token); rec.Code != 429 || !strings.Contains(rec.Body.String(), "captcha_required") {
			t.Fatalf("cross-task CAPTCHA bypass: %d %s", rec.Code, rec.Body.String())
		}
	}
	if messages, _ := s.store.Messages(tasks[1].ID); len(messages) != 0 || forwarded != messageBurstLimit || verifyCalls != 1 {
		t.Fatal("rejected message persisted, forwarded, or malformed proof reached verifier")
	}
	if rec := authed(handler, http.MethodPost, "/api/tasks/"+tasks[2].ID+"/messages", strings.NewReader(`{"content":"other"}`), other); rec.Code != http.StatusAccepted {
		t.Fatal("another user's quota affected")
	}
	if rec := post(tasks[1], strings.Repeat("a", 64)); rec.Code != http.StatusAccepted {
		t.Fatalf("proof rejected: %d %s", rec.Code, rec.Body.String())
	}
	if messages, _ := s.store.Messages(tasks[1].ID); len(messages) != 1 {
		t.Fatal("verified message not persisted exactly once")
	}
	for i := 1; i < messageBurstLimit; i++ {
		post(tasks[0], "")
	}
	if rec := post(tasks[0], strings.Repeat("a", 64)); rec.Code != 429 {
		t.Fatal("spent token accepted")
	}
	s.captcha = nil
	if rec := post(tasks[0], strings.Repeat("c", 64)); rec.Code != 503 {
		t.Fatal("missing verifier bypassed")
	}
	s.cfg.CaptchaEnabled = false
	if rec := post(tasks[0], ""); rec.Code != http.StatusAccepted {
		t.Fatal("development disable flag ignored")
	}
}
