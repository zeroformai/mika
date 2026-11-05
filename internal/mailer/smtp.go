// Package mailer provides host-side SMTP delivery for account emails.
package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// Config stays on the host and must never be sent to browsers or task containers.
type Config struct {
	Host               string
	Port               int
	Security           string // tls (implicit TLS), starttls, or none
	Username           string
	Password           string
	From               string
	InsecureSkipVerify bool // Explicit opt-in for servers with self-signed certificates.
}

func (c Config) Enabled() bool { return c.Host != "" }

func (c Config) Validate() error {
	if !c.Enabled() {
		return nil
	}
	if strings.ContainsAny(c.Host, "\r\n\t /\\") || c.Port < 1 || c.Port > 65535 {
		return errors.New("SMTP 主机或端口无效")
	}
	switch c.Security {
	case "tls", "starttls", "none":
	default:
		return errors.New("SMTP 安全模式必须是 tls、starttls 或 none")
	}
	if c.InsecureSkipVerify && c.Security == "none" {
		return errors.New("SMTP 明文模式不能设置跳过证书校验")
	}
	if (c.Username == "") != (c.Password == "") || strings.ContainsRune(c.Username+c.Password, '\x00') {
		return errors.New("SMTP 账号和密码必须同时填写且不能包含空字符")
	}
	if _, err := address(c.From); err != nil {
		return errors.New("SMTP 发件地址无效")
	}
	return nil
}

// Client opens a separate SMTP session per delivery; concurrent sends are safe.
type Client struct{ Config Config }

// InlineImage is a PNG embedded in the message and referenced as cid:CID.
type InlineImage struct {
	CID string
	PNG []byte
}

var ErrDisabled = errors.New("SMTP 未配置")

// Send delivers a UTF-8 plain-text email. It never retries an ambiguous delivery.
func (c *Client) Send(ctx context.Context, to, subject, body string) error {
	return c.SendHTML(ctx, to, subject, body, "")
}

// SendHTML delivers alternative plain-text and HTML versions of the same email.
// Clients without HTML support can still read the complete plain-text version.
func (c *Client) SendHTML(ctx context.Context, to, subject, body, htmlBody string, images ...InlineImage) error {
	if !c.Config.Enabled() {
		return ErrDisabled
	}
	if err := c.Config.Validate(); err != nil {
		return err
	}
	from, _ := address(c.Config.From)
	recipient, err := address(to)
	if err != nil {
		return errors.New("SMTP 收件地址无效")
	}
	if strings.ContainsAny(subject, "\r\n\x00") {
		return errors.New("SMTP 邮件主题无效")
	}
	message, err := compose(from, recipient, subject, body, htmlBody, images...)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	endpoint := net.JoinHostPort(c.Config.Host, strconv.Itoa(c.Config.Port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", endpoint)
	if err != nil {
		return errors.New("SMTP 连接失败")
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return errors.New("SMTP 设置连接超时失败")
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	tlsConfig := &tls.Config{
		ServerName:         c.Config.Host,
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: c.Config.InsecureSkipVerify, // Explicit administrator setting.
	}
	var transport net.Conn = conn
	if c.Config.Security == "tls" {
		secured := tls.Client(conn, tlsConfig)
		if err := secured.HandshakeContext(ctx); err != nil {
			return errors.New("SMTP TLS 握手失败")
		}
		transport = secured
	}
	client, err := smtp.NewClient(transport, c.Config.Host)
	if err != nil {
		return errors.New("SMTP 服务握手失败")
	}
	defer client.Close()
	if c.Config.Security == "starttls" {
		if err := client.StartTLS(tlsConfig); err != nil {
			return errors.New("SMTP STARTTLS 握手失败")
		}
	}
	if c.Config.Username != "" {
		ok, mechanisms := client.Extension("AUTH")
		if !ok {
			return errors.New("SMTP 服务不支持认证")
		}
		var mechanism string
		for _, candidate := range strings.Fields(strings.ToUpper(mechanisms)) {
			if candidate == "PLAIN" {
				mechanism = candidate
				break
			}
			if candidate == "LOGIN" {
				mechanism = candidate
			}
		}
		if mechanism == "" {
			return errors.New("SMTP 服务不支持 PLAIN 或 LOGIN 认证")
		}
		// A custom Auth permits plaintext only when explicitly configured as none.
		auth := &passwordAuth{username: c.Config.Username, password: c.Config.Password, mechanism: mechanism, allowPlaintext: c.Config.Security == "none"}
		if err := client.Auth(auth); err != nil {
			// Do not expose server responses, which can echo credentials.
			return errors.New("SMTP 认证失败")
		}
	}
	if err := client.Mail(from.Address); err != nil {
		return errors.New("SMTP 发件地址被拒绝")
	}
	if err := client.Rcpt(recipient.Address); err != nil {
		return errors.New("SMTP 收件地址被拒绝")
	}
	w, err := client.Data()
	if err != nil {
		return errors.New("SMTP 无法提交邮件")
	}
	if _, err := w.Write(message); err != nil {
		return errors.New("SMTP 写入邮件失败，投递状态未知")
	}
	if err := w.Close(); err != nil {
		return errors.New("SMTP 提交邮件失败，投递状态未知")
	}
	// DATA acceptance confirms delivery to the relay even if QUIT then fails.
	_ = client.Quit()
	return nil
}

func address(raw string) (*mail.Address, error) {
	if strings.ContainsAny(raw, "\r\n\x00") {
		return nil, errors.New("invalid address")
	}
	parsed, err := mail.ParseAddress(raw)
	if err != nil || !strings.Contains(parsed.Address, "@") {
		return nil, errors.New("invalid address")
	}
	return parsed, nil
}

func compose(from, to *mail.Address, subject, body, htmlBody string, images ...InlineImage) ([]byte, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, errors.New("SMTP 生成邮件标识失败")
	}
	_, domain, _ := strings.Cut(from.Address, "@")
	var out strings.Builder
	fmt.Fprintf(&out, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%x@%s>\r\nMIME-Version: 1.0\r\n",
		from.String(), to.String(), mime.BEncoding.Encode("UTF-8", subject), time.Now().Format(time.RFC1123Z), id, domain)
	if htmlBody == "" {
		out.WriteString("Content-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
		out.WriteString(encodeBody(body))
		return []byte(out.String()), nil
	}
	var alternatives bytes.Buffer
	writer := multipart.NewWriter(&alternatives)
	for _, part := range []struct{ mediaType, body string }{{"text/plain", body}, {"text/html", htmlBody}} {
		header := textproto.MIMEHeader{}
		header.Set("Content-Type", part.mediaType+"; charset=UTF-8")
		header.Set("Content-Transfer-Encoding", "base64")
		w, err := writer.CreatePart(header)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(encodeBody(part.body))); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	alternativeType := mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": writer.Boundary()})
	if len(images) == 0 {
		fmt.Fprintf(&out, "Content-Type: %s\r\n\r\n", alternativeType)
		out.Write(alternatives.Bytes())
		return []byte(out.String()), nil
	}
	var related bytes.Buffer
	assets := multipart.NewWriter(&related)
	header := textproto.MIMEHeader{"Content-Type": {alternativeType}}
	w, err := assets.CreatePart(header)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(alternatives.Bytes()); err != nil {
		return nil, err
	}
	for _, asset := range images {
		if asset.CID == "" || strings.ContainsAny(asset.CID, "\r\n\x00<> \t") || len(asset.PNG) == 0 {
			return nil, errors.New("SMTP 内嵌图片无效")
		}
		header := textproto.MIMEHeader{
			"Content-Type":              {"image/png"},
			"Content-ID":                {"<" + asset.CID + ">"},
			"Content-Disposition":       {"inline"},
			"Content-Transfer-Encoding": {"base64"},
		}
		w, err := assets.CreatePart(header)
		if err != nil {
			return nil, err
		}
		// Binary image bytes must not undergo text newline normalization.
		if _, err := w.Write([]byte(wrapBase64(asset.PNG))); err != nil {
			return nil, err
		}
	}
	if err := assets.Close(); err != nil {
		return nil, err
	}
	fmt.Fprintf(&out, "Content-Type: %s\r\n\r\n", mime.FormatMediaType("multipart/related", map[string]string{"boundary": assets.Boundary(), "type": "multipart/alternative"}))
	out.Write(related.Bytes())
	return []byte(out.String()), nil
}

func encodeBody(body string) string {
	body = strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")
	return wrapBase64([]byte(body))
}

func wrapBase64(body []byte) string {
	var out strings.Builder
	encoded := base64.StdEncoding.EncodeToString(body)
	for len(encoded) > 76 {
		out.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	out.WriteString(encoded + "\r\n")
	return out.String()
}

type passwordAuth struct {
	username, password, mechanism string
	allowPlaintext                bool
	step                          int
}

func (a *passwordAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS && !a.allowPlaintext {
		return "", nil, errors.New("SMTP 认证需要 TLS")
	}
	if a.mechanism == "PLAIN" {
		return "PLAIN", []byte("\x00" + a.username + "\x00" + a.password), nil
	}
	return "LOGIN", nil, nil
}

func (a *passwordAuth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	if a.mechanism == "LOGIN" {
		a.step++
		switch a.step {
		case 1:
			return []byte(a.username), nil
		case 2:
			return []byte(a.password), nil
		}
	}
	return nil, errors.New("SMTP 认证响应无效")
}
