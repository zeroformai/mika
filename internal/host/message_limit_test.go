package host

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type messageConcurrencyFixture struct {
	s        *Server
	handler  http.Handler
	session  *http.Cookie
	other    *http.Cookie
	tasks    []Task
	mu       sync.Mutex
	busy     map[string]bool
	forwards int
}

func newMessageConcurrencyFixture(t *testing.T) *messageConcurrencyFixture {
	t.Helper()
	s, handler := securityServer(t)
	user := securityAccount(t, s, "sender@example.com", "test-password")
	other := securityAccount(t, s, "other@example.com", "test-password")
	f := &messageConcurrencyFixture{s: s, handler: handler, busy: make(map[string]bool)}
	f.session = securitySession(t, s, user)
	f.other = securitySession(t, s, other)
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		token := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/health":
			writeJSON(w, 200, map[string]bool{"busy": f.busy[token]})
		case "/message":
			if r.Header.Get("X-Captcha-Token") != "" {
				t.Error("CAPTCHA token leaked to agent")
			}
			f.busy[token] = true
			f.forwards++
			w.WriteHeader(http.StatusAccepted)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(agent.Close)
	_, portText, _ := net.SplitHostPort(agent.Listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	s.quick = agent.Client()
	for i := 0; i < 7; i++ {
		userID := user.ID
		if i == 6 {
			userID = other.ID
		}
		task, err := s.store.Insert(userID, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.store.SetContainer(task.ID, "test", "running", port); err != nil {
			t.Fatal(err)
		}
		f.tasks = append(f.tasks, task)
	}
	s.cfg.CaptchaEnabled = true
	return f
}

func (f *messageConcurrencyFixture) post(index int, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/tasks/"+f.tasks[index].ID+"/messages", strings.NewReader(`{"content":"hello"}`))
	if index == 6 {
		req.AddCookie(f.other)
	} else {
		req.AddCookie(f.session)
	}
	if token != "" {
		req.Header.Set("X-Captcha-Token", token)
	}
	return request(f.handler, req)
}

func TestMessageCaptchaConcurrencyThresholdAndRelease(t *testing.T) {
	f := newMessageConcurrencyFixture(t)
	for i := 0; i < messageConcurrentLimit; i++ {
		if rec := f.post(i, ""); rec.Code != 202 {
			t.Fatalf("send %d within limit: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	if rec := f.post(3, ""); rec.Code != 429 || !strings.Contains(rec.Body.String(), "captcha_required") {
		t.Fatalf("fourth task: %d %s", rec.Code, rec.Body.String())
	}
	if messages, _ := f.s.store.Messages(f.tasks[3].ID); len(messages) != 0 || f.forwards != 3 {
		t.Fatal("blocked message persisted or forwarded")
	}
	if rec := f.post(6, ""); rec.Code != 202 {
		t.Fatal("other account affected")
	}
	// Queueing on an already active task does not create a fourth task.
	for i := 0; i < 25; i++ {
		if rec := f.post(0, ""); rec.Code != 202 {
			t.Fatalf("old frequency limit still active: %d", rec.Code)
		}
	}
	f.mu.Lock()
	f.busy["Bearer "+f.tasks[0].Token] = false
	f.mu.Unlock()
	if rec := f.post(3, ""); rec.Code != 202 {
		t.Fatalf("finished task did not release slot: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMessageCaptchaProofIsSingleUse(t *testing.T) {
	f := newMessageConcurrencyFixture(t)
	for i := 0; i < 3; i++ {
		f.post(i, "")
	}
	calls := 0
	used := false
	verifier := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.URL.Path != "/captcha/v1/siteverify" || r.Header.Get("Authorization") != "Bearer secret" || body["action"] != "message" || body["ip"] != "192.0.2.1" {
			t.Errorf("incorrect verification binding: %v", body)
		}
		valid := body["token"] == strings.Repeat("a", 64) && !used
		used = used || valid
		writeJSON(w, 200, map[string]bool{"success": valid})
	}))
	defer verifier.Close()
	f.s.captcha = &captchaService{url: verifier.URL, secret: "secret", client: verifier.Client()}
	for _, token := range []string{"", "invalid", strings.Repeat("b", 64)} {
		if rec := f.post(3, token); rec.Code != 429 {
			t.Fatalf("bad proof accepted: %d", rec.Code)
		}
	}
	if calls != 1 {
		t.Fatal("malformed token reached verifier")
	}
	if rec := f.post(3, strings.Repeat("a", 64)); rec.Code != 202 {
		t.Fatalf("valid proof rejected: %d %s", rec.Code, rec.Body.String())
	}
	if messages, _ := f.s.store.Messages(f.tasks[3].ID); len(messages) != 1 {
		t.Fatal("verified message not persisted exactly once")
	}
	if rec := f.post(4, strings.Repeat("a", 64)); rec.Code != 429 {
		t.Fatal("spent proof accepted")
	}
	f.s.captcha = nil
	if rec := f.post(4, strings.Repeat("c", 64)); rec.Code != 503 {
		t.Fatal("missing verifier bypassed")
	}
	f.s.cfg.CaptchaEnabled = false
	if rec := f.post(4, ""); rec.Code != 202 {
		t.Fatal("development disable ignored")
	}
}

func TestSimultaneousMessagesCannotBypassConcurrencyCaptcha(t *testing.T) {
	f := newMessageConcurrencyFixture(t)
	start := make(chan struct{})
	results := make(chan int, 6)
	for i := 0; i < 6; i++ {
		go func(index int) {
			<-start
			results <- f.post(index, "").Code
		}(i)
	}
	close(start)
	accepted, challenged := 0, 0
	for i := 0; i < 6; i++ {
		switch code := <-results; code {
		case 202:
			accepted++
		case 429:
			challenged++
		default:
			t.Errorf("unexpected status: %d", code)
		}
	}
	if accepted != 3 || challenged != 3 {
		t.Fatalf("accepted=%d challenged=%d", accepted, challenged)
	}
}
