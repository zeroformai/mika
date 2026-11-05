package mailer

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A real local SMTP peer checks wire behavior without sending external emails.
func smtpPeer(t *testing.T, mode, mechanism string, rejectAuth bool) (Config, <-chan string) {
	t.Helper()
	certServer := httptest.NewTLSServer(nil)
	tlsConfig := certServer.TLS.Clone()
	certServer.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if mode == "tls" {
		listener = tls.NewListener(listener, tlsConfig)
	}
	t.Cleanup(func() { _ = listener.Close() })
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	portNumber, _ := strconv.Atoi(port)
	messages := make(chan string, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		peer := textproto.NewConn(conn)
		if err := peer.PrintfLine("220 local SMTP"); err != nil {
			return
		}
		secured := mode == "tls"
		authed := false
		for {
			line, err := peer.ReadLine()
			if err != nil {
				return
			}
			command, arg, _ := strings.Cut(line, " ")
			switch command {
			case "EHLO":
				_ = peer.PrintfLine("250-localhost")
				if mode == "starttls" && !secured {
					_ = peer.PrintfLine("250-STARTTLS")
				}
				_ = peer.PrintfLine("250 AUTH %s", mechanism)
			case "STARTTLS":
				_ = peer.PrintfLine("220 ready")
				securedConn := tls.Server(conn, tlsConfig)
				if err := securedConn.Handshake(); err != nil {
					return
				}
				peer = textproto.NewConn(securedConn)
				secured = true
			case "AUTH":
				if mode != "none" && !secured {
					_ = peer.PrintfLine("530 TLS required")
					continue
				}
				if rejectAuth {
					_ = peer.PrintfLine("535 rejected host-only-secret")
					continue
				}
				if mechanism == "LOGIN" {
					if arg != "LOGIN" {
						_ = peer.PrintfLine("504 bad mechanism")
						continue
					}
					_ = peer.PrintfLine("334 VXNlcm5hbWU6")
					username, err := peer.ReadLine()
					if err != nil {
						return
					}
					_ = peer.PrintfLine("334 UGFzc3dvcmQ6")
					password, err := peer.ReadLine()
					if err != nil {
						return
					}
					authed = username == base64.StdEncoding.EncodeToString([]byte("auth@example.com")) && password == base64.StdEncoding.EncodeToString([]byte("host-only-secret"))
				} else {
					_, encoded, _ := strings.Cut(arg, " ")
					decoded, _ := base64.StdEncoding.DecodeString(encoded)
					authed = strings.HasPrefix(arg, "PLAIN ") && string(decoded) == "\x00auth@example.com\x00host-only-secret"
				}
				if authed {
					_ = peer.PrintfLine("235 authenticated")
				} else {
					_ = peer.PrintfLine("535 invalid credentials")
				}
			case "MAIL", "RCPT":
				if !authed {
					_ = peer.PrintfLine("530 auth required")
					continue
				}
				_ = peer.PrintfLine("250 accepted")
			case "DATA":
				_ = peer.PrintfLine("354 send data")
				body, err := io.ReadAll(peer.DotReader())
				if err != nil {
					return
				}
				messages <- string(body)
				_ = peer.PrintfLine("250 queued")
			case "QUIT":
				_ = peer.PrintfLine("221 bye")
				return
			default:
				_ = peer.PrintfLine("500 unsupported")
			}
		}
	}()
	t.Cleanup(func() { _ = listener.Close(); <-done })
	return Config{Host: host, Port: portNumber, Security: mode, Username: "auth@example.com", Password: "host-only-secret", From: "Mika <auth@example.com>", InsecureSkipVerify: mode != "none"}, messages
}

func TestSendSMTP(t *testing.T) {
	for _, mode := range []string{"none", "tls", "starttls"} {
		for _, mechanism := range []string{"PLAIN", "LOGIN"} {
			t.Run(mode+"/"+mechanism, func(t *testing.T) {
				cfg, messages := smtpPeer(t, mode, mechanism, false)
				client := &Client{Config: cfg}
				body := "你好，这是账号邮件。\n.第二行\n" + strings.Repeat("邮件内容", 100)
				if err := client.Send(context.Background(), "用户 <user@example.com>", "账号验证", body); err != nil {
					t.Fatal(err)
				}
				message, err := mail.ReadMessage(strings.NewReader(<-messages))
				if err != nil {
					t.Fatal(err)
				}
				subject, err := (&mime.WordDecoder{}).DecodeHeader(message.Header.Get("Subject"))
				if err != nil || subject != "账号验证" {
					t.Fatalf("subject = %q: %v", subject, err)
				}
				decoded, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, message.Body))
				if err != nil {
					t.Fatal(err)
				}
				if string(decoded) != strings.ReplaceAll(body, "\n", "\r\n") {
					t.Fatal("UTF-8 body corrupted")
				}
				if message.Header.Get("Message-ID") == "" || message.Header.Get("Date") == "" {
					t.Fatal("missing message headers")
				}
			})
		}
	}
}

func TestSelfSignedCertificateRequiresExplicitOptIn(t *testing.T) {
	for _, mode := range []string{"tls", "starttls"} {
		t.Run(mode, func(t *testing.T) {
			cfg, _ := smtpPeer(t, mode, "PLAIN", false)
			cfg.InsecureSkipVerify = false
			if err := (&Client{Config: cfg}).Send(context.Background(), "user@example.com", "test", "test"); err == nil {
				t.Fatal("untrusted certificate accepted")
			}
		})
	}
}

func TestAuthFailureDoesNotExposeServerResponse(t *testing.T) {
	cfg, _ := smtpPeer(t, "none", "PLAIN", true)
	err := (&Client{Config: cfg}).Send(context.Background(), "user@example.com", "test", "test")
	if err == nil || strings.Contains(err.Error(), cfg.Password) {
		t.Fatalf("unsafe error: %v", err)
	}
}

func TestSendRejectsHeaderInjectionAndDisabledConfig(t *testing.T) {
	if err := (&Client{}).Send(context.Background(), "user@example.com", "test", "test"); err != ErrDisabled {
		t.Fatalf("disabled: %v", err)
	}
	cfg := Config{Host: "127.0.0.1", Port: 1, Security: "none", From: "auth@example.com"}
	for _, tc := range []struct{ to, subject string }{
		{"user@example.com\r\nBcc: other@example.com", "test"},
		{"user@example.com", "test\nBcc: other@example.com"},
		{"user@example.com, other@example.com", "test"},
	} {
		err := (&Client{Config: cfg}).Send(context.Background(), tc.to, tc.subject, "test")
		if err == nil || strings.Contains(err.Error(), "连接失败") {
			t.Fatalf("invalid headers reached SMTP: %v", err)
		}
	}
}

func TestCancellationInterruptsSMTPGreeting(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	portNumber, _ := strconv.Atoi(port)
	accepted := make(chan struct{})
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		close(accepted)
		_, _ = io.Copy(io.Discard, conn)
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- (&Client{Config: Config{Host: host, Port: portNumber, Security: "none", From: "auth@example.com"}}).Send(ctx, "user@example.com", "test", "test")
	}()
	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("connection not opened")
	}
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("canceled send succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not interrupt greeting")
	}
}

func TestConfigValidation(t *testing.T) {
	for _, cfg := range []Config{
		{Host: "mail.example.com", Port: 0, Security: "tls", From: "auth@example.com"},
		{Host: "mail.example.com", Port: 465, Security: "invalid", From: "auth@example.com"},
		{Host: "mail.example.com", Port: 465, Security: "none", From: "auth@example.com", InsecureSkipVerify: true},
		{Host: "mail.example.com", Port: 465, Security: "tls", From: "invalid"},
		{Host: "mail.example.com", Port: 465, Security: "tls", From: "auth@example.com", Username: "auth@example.com"},
	} {
		if err := cfg.Validate(); err == nil {
			t.Fatal("invalid SMTP configuration accepted")
		}
	}
}

func TestSendHTMLContainsBothMIMEAlternatives(t *testing.T) {
	cfg, messages := smtpPeer(t, "tls", "PLAIN", false)
	plain, html := "验证码：012345\n10 分钟内有效", "<!DOCTYPE html><html><body><strong>012345</strong><p>10 分钟内有效</p></body></html>"
	if err := (&Client{Config: cfg}).SendHTML(context.Background(), "user@example.com", "邮箱验证", plain, html); err != nil {
		t.Fatal(err)
	}
	message, err := mail.ReadMessage(strings.NewReader(<-messages))
	if err != nil {
		t.Fatal(err)
	}
	kind, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/alternative" {
		t.Fatal("missing MIME alternative envelope", err)
	}
	reader := multipart.NewReader(message.Body, params["boundary"])
	for i, expected := range []string{plain, html} {
		part, err := reader.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		kind, params, err := mime.ParseMediaType(part.Header.Get("Content-Type"))
		wantKind := []string{"text/plain", "text/html"}[i]
		if err != nil || kind != wantKind || params["charset"] != "UTF-8" {
			t.Fatalf("wrong alternative type: %s", kind)
		}
		decoded, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
		if err != nil || string(decoded) != strings.ReplaceAll(expected, "\n", "\r\n") {
			t.Fatalf("damaged MIME alternative: %v", err)
		}
	}
	if _, err := reader.NextPart(); err != io.EOF {
		t.Fatal("unexpected MIME parts", err)
	}
}

func TestInlinePNGIsRelatedToHTMLAndPreservesBinaryBytes(t *testing.T) {
	cfg, messages := smtpPeer(t, "tls", "PLAIN", false)
	// Include bare newlines and CRLF to detect accidental text normalization.
	png := []byte("\x89PNG\r\n\x1a\n\x00binary\n\r\n")
	html := `<img src="cid:mika-logo" alt="Mika"><p>012345</p>`
	if err := (&Client{Config: cfg}).SendHTML(context.Background(), "user@example.com", "邮箱验证", "012345", html, InlineImage{CID: "mika-logo", PNG: png}); err != nil {
		t.Fatal(err)
	}
	message, err := mail.ReadMessage(strings.NewReader(<-messages))
	if err != nil {
		t.Fatal(err)
	}
	kind, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/related" || params["type"] != "multipart/alternative" {
		t.Fatal("missing related MIME envelope", err)
	}
	reader := multipart.NewReader(message.Body, params["boundary"])
	alternative, err := reader.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	kind, params, err = mime.ParseMediaType(alternative.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/alternative" {
		t.Fatal("missing text alternatives", err)
	}
	parts := multipart.NewReader(alternative, params["boundary"])
	for _, expected := range []string{"012345", html} {
		part, err := parts.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
		if err != nil || string(decoded) != expected {
			t.Fatal("text alternative damaged", err)
		}
	}
	asset, err := reader.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	if asset.Header.Get("Content-ID") != "<mika-logo>" || asset.Header.Get("Content-Type") != "image/png" || asset.Header.Get("Content-Disposition") != "inline" {
		t.Fatal("logo is not an inline PNG")
	}
	decoded, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, asset))
	if err != nil || !bytes.Equal(decoded, png) {
		t.Fatal("logo bytes corrupted", err)
	}
	if _, err := reader.NextPart(); err != io.EOF {
		t.Fatal("unexpected related parts", err)
	}
}
