package host

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type captchaService struct {
	url    string
	secret string
	client *http.Client
	cmd    *exec.Cmd
	input  io.WriteCloser
	done   chan struct{}
	once   sync.Once
}

// The service binds an OS-assigned loopback port. Its per-process secret is
// sent through stdin, never through argv, public configuration or the browser.
func startLocalCaptcha(cfg Config) (*captchaService, error) {
	secret, err := randomHex(32)
	if err != nil {
		return nil, err
	}
	script, err := filepath.Abs(filepath.Join(cfg.Root, "scripts", "ncaptcha-service.mjs"))
	if err != nil {
		return nil, err
	}
	node := cfg.CaptchaNode
	if node == "" {
		node = "node"
	}
	cmd := exec.Command(node, script)
	hideCaptchaWindow(cmd)
	// The child needs no model keys, MCP credentials or application environment.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "PATH", "SYSTEMROOT", "WINDIR", "TEMP", "TMP", "HOME", "USERPROFILE":
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Stderr = os.Stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		_ = input.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = input.Close()
		_ = output.Close()
		return nil, fmt.Errorf("需要 Node.js >= 22.5 和 third_party/ncaptcha 源码: %w", err)
	}
	service := &captchaService{
		secret: secret, cmd: cmd, input: input, done: make(chan struct{}),
		client: &http.Client{
			Timeout:       10 * time.Second,
			Transport:     &http.Transport{ResponseHeaderTimeout: 10 * time.Second},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	go func() {
		if err := cmd.Wait(); err != nil {
			log.Printf("本地验证码进程退出: %v", err)
		}
		close(service.done)
	}()
	ready := false
	defer func() {
		if !ready {
			service.close()
		}
	}()
	if err := json.NewEncoder(input).Encode(map[string]string{"secret": secret}); err != nil {
		return nil, err
	}
	startup := make(chan error, 1)
	go func() {
		var message struct {
			URL string `json:"url"`
		}
		err := json.NewDecoder(io.LimitReader(output, 4096)).Decode(&message)
		if err == nil {
			u, parseErr := url.Parse(message.URL)
			if parseErr != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
				err = errors.New("本地验证码启动响应不正确")
			} else {
				service.url = message.URL
			}
		}
		startup <- err
	}()
	select {
	case err := <-startup:
		if err != nil {
			return nil, fmt.Errorf("读取验证码启动状态: %w", err)
		}
	case <-time.After(15 * time.Second):
		return nil, errors.New("本地验证码启动超时")
	}
	ready = true
	log.Print("本地 nCaptcha 已启动（严格模式）")
	return service, nil
}

func (c *captchaService) close() {
	c.once.Do(func() {
		_ = c.input.Close()
		select {
		case <-c.done:
		case <-time.After(3 * time.Second):
			_ = c.cmd.Process.Kill()
			<-c.done
		}
		c.client.CloseIdleConnections()
	})
}

// Use the connection address consistently for challenges, consumption and
// auth limits. Untrusted Forwarded/X-Forwarded-For headers never determine it.
func authClientIP(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	if parsed := net.ParseIP(ip); parsed != nil {
		return parsed.String()
	}
	return ip
}

func (s *Server) captchaRoutes(mux *http.ServeMux) {
	for _, route := range []string{
		"GET /captcha/v1/pow", "POST /captcha/v1/pow", "POST /captcha/v1/verify",
		"POST /captcha/v1/challenge", "POST /captcha/v1/cancel",
		"POST /captcha/v1/compat",
		"GET /captcha/assets/captcha.js", "GET /captcha/assets/captcha.esm.js",
		"GET /captcha/assets/captcha.css", "GET /captcha/assets/pow-worker.js",
	} {
		mux.HandleFunc(route, s.proxyCaptcha)
	}
	// siteverify must remain private even when the user supplies credentials.
	for _, method := range []string{"GET", "POST"} {
		mux.HandleFunc(method+" /captcha/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	}
}

func (s *Server) proxyCaptcha(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.CaptchaEnabled {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if s.captcha == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "安全验证暂时不可用，请稍后重试"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "验证码请求过大或格式不正确"})
		return
	}
	upstream, err := http.NewRequestWithContext(r.Context(), r.Method, s.captcha.url+r.URL.RequestURI(), bytes.NewReader(body))
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "安全验证暂时不可用"})
		return
	}
	// protectBrowser has already validated Host, Origin and Fetch Metadata.
	// Forward only the browser context used by risk assessment and the trusted IP.
	// Cookies, credentials and client-supplied forwarding headers stay private.
	upstream.Header.Set("Content-Type", r.Header.Get("Content-Type"))
	upstream.Header.Set("X-Forwarded-For", authClientIP(r))
	for _, name := range []string{"User-Agent", "Accept", "Accept-Language", "Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-Dest", "Sec-CH-UA-Mobile"} {
		upstream.Header[name] = r.Header.Values(name)
	}
	response, err := s.captcha.client.Do(upstream)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "安全验证暂时不可用，请稍后重试"})
		return
	}
	defer response.Body.Close()
	for _, name := range []string{"Content-Type", "Retry-After"} {
		if value := response.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, response.Body)
	}
}

func (s *Server) verifyCaptcha(w http.ResponseWriter, r *http.Request, action, email string) bool {
	if !s.cfg.CaptchaEnabled {
		return true
	}
	token := r.PostForm.Get("captcha_token")
	_, err := hex.DecodeString(token)
	if len(r.PostForm["captcha_token"]) != 1 || r.URL.Query().Has("captcha_token") || len(token) != 64 || err != nil {
		s.renderAuth(w, http.StatusBadRequest, action, email, "请完成安全验证后重试")
		return false
	}
	code, message := s.consumeCaptcha(r, token, action)
	if code != http.StatusOK {
		s.renderAuth(w, code, action, email, message)
		return false
	}
	return true
}

// consumeCaptcha checks purpose and IP and consumes a token exactly once.
func (s *Server) consumeCaptcha(r *http.Request, token, action string) (int, string) {
	decoded, err := hex.DecodeString(token)
	if err != nil || len(decoded) != 32 {
		return http.StatusBadRequest, "请完成安全验证后重试"
	}
	if s.captcha == nil {
		return http.StatusServiceUnavailable, "安全验证暂时不可用，请稍后重试"
	}
	body, _ := json.Marshal(map[string]string{"token": token, "ip": authClientIP(r), "action": action})
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, s.captcha.url+"/captcha/v1/siteverify", bytes.NewReader(body))
	if err != nil {
		return http.StatusServiceUnavailable, "安全验证暂时不可用，请稍后重试"
	}
	req.Header.Set("Authorization", "Bearer "+s.captcha.secret)
	req.Header.Set("Content-Type", "application/json")
	response, err := s.captcha.client.Do(req)
	if err != nil {
		return http.StatusServiceUnavailable, "安全验证暂时不可用，请重新验证后重试"
	}
	defer response.Body.Close()
	var result struct {
		Success *bool `json:"success"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 1024)).Decode(&result) != nil || result.Success == nil {
		return http.StatusServiceUnavailable, "安全验证暂时不可用，请重新验证后重试"
	}
	if !*result.Success {
		return http.StatusBadRequest, "安全验证已失效，请重新验证"
	}
	return http.StatusOK, ""
}
