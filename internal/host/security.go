package host

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const proxySecretHeader = "X-Mika-Proxy-Secret"

func validateBrowserSecurity(cfg Config) error {
	if cfg.PublicOrigin != "" {
		origin, err := parseOrigin(cfg.PublicOrigin)
		if err != nil {
			return fmt.Errorf("MIKA_PUBLIC_ORIGIN: %w", err)
		}
		if origin.Scheme != "https" && !loopbackHost(origin.Hostname()) {
			return fmt.Errorf("MIKA_PUBLIC_ORIGIN: 远程访问必须使用 HTTPS")
		}
	}
	if cfg.ProxySecret != "" {
		if cfg.PublicOrigin == "" {
			return fmt.Errorf("MIKA_PROXY_SECRET: 必须同时设置 MIKA_PUBLIC_ORIGIN")
		}
		if len(cfg.ProxySecret) < 32 || len(cfg.ProxySecret) > 256 {
			return fmt.Errorf("MIKA_PROXY_SECRET: 必须是 32 到 256 字节的随机可打印 ASCII 字符")
		}
		for _, c := range cfg.ProxySecret {
			if c < '!' || c > '~' {
				return fmt.Errorf("MIKA_PROXY_SECRET: 必须是 32 到 256 字节的随机可打印 ASCII 字符")
			}
		}
	}
	return nil
}

func parseOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(u.Host, ":") || strings.ContainsAny(raw, "\r\n\t ?#") {
		return nil, fmt.Errorf("必须使用不含路径的 http(s) 来源地址")
	}
	if port := u.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return nil, fmt.Errorf("来源地址端口无效")
		}
	}
	// Origins are also emitted as CSP sources. Accept only DNS names and IP
	// literals, excluding wildcards and punctuation with CSP meaning.
	if strings.HasPrefix(u.Host, "[") != strings.Contains(u.Hostname(), ":") {
		return nil, fmt.Errorf("来源地址主机名无效")
	}
	if host := u.Hostname(); net.ParseIP(host) == nil {
		if len(host) > 253 {
			return nil, fmt.Errorf("来源地址主机名无效")
		}
		for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
			if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return nil, fmt.Errorf("来源地址主机名无效")
			}
			for _, c := range label {
				if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
					return nil, fmt.Errorf("来源地址主机名无效")
				}
			}
		}
	}
	return u, nil
}

func originPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func equalOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && originPort(a) == originPort(b)
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Check the host on reads as well as writes, to reject DNS rebinding against the
// local console. A public origin pins both the host and scheme behind a proxy.
func (s *Server) protectBrowser(next http.Handler) http.Handler {
	csrf := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if s.cfg.ProxySecret != "" {
			// This credential belongs to the trusted gateway, never the browser.
			// Hash before comparing so comparison time does not depend on length.
			values := r.Header.Values(proxySecretHeader)
			provided := sha256.Sum256([]byte(r.Header.Get(proxySecretHeader)))
			wanted := sha256.Sum256([]byte(s.cfg.ProxySecret))
			if len(values) != 1 || subtle.ConstantTimeCompare(provided[:], wanted[:]) != 1 {
				http.Error(w, "请求网关未授权", http.StatusForbidden)
				return
			}
		}
		// Do not let downstream handlers forward or expose gateway credentials.
		r.Header.Del(proxySecretHeader)
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		expected, err := parseOrigin(scheme + "://" + r.Host)
		if err != nil {
			http.Error(w, "请求地址不正确", http.StatusForbidden)
			return
		}
		if s.cfg.PublicOrigin != "" {
			public, err := parseOrigin(s.cfg.PublicOrigin)
			if err != nil {
				http.Error(w, "来源配置不正确", http.StatusServiceUnavailable)
				return
			}
			// PublicOrigin supplies the external scheme; forwarded headers are
			// deliberately ignored. The reverse proxy must preserve Host.
			expected.Scheme = public.Scheme
			if !equalOrigin(expected, public) {
				http.Error(w, "请求地址不正确", http.StatusForbidden)
				return
			}
		} else if host := s.cfg.Host; host != "" && host != "0.0.0.0" && host != "::" {
			if (!strings.EqualFold(expected.Hostname(), host) && !(loopbackHost(host) && loopbackHost(expected.Hostname()))) || (s.cfg.Port != "" && originPort(expected) != s.cfg.Port) {
				http.Error(w, "请求地址不正确", http.StatusForbidden)
				return
			}
		}
		if expected.Scheme != "https" && !loopbackHost(expected.Hostname()) {
			http.Error(w, "远程访问需要 HTTPS；请配置 MIKA_PUBLIC_ORIGIN 和反向代理", http.StatusUpgradeRequired)
			return
		}
		if values := r.Header.Values("Origin"); len(values) > 0 {
			origin, err := parseOrigin(r.Header.Get("Origin"))
			if len(values) != 1 || err != nil || !equalOrigin(origin, expected) {
				http.Error(w, "请求来源不正确", http.StatusForbidden)
				return
			}
		}
		// Reads need protection too: block cross-site fetches, scripts, images,
		// frames and event streams, while allowing links to the official site.
		site := r.Header.Get("Sec-Fetch-Site")
		navigation := (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document"
		if (site == "cross-site" || site == "same-site") && !navigation {
			http.Error(w, "请求来源不正确", http.StatusForbidden)
			return
		}
		// Older browsers and simple mirroring proxies may only send Referer.
		if !navigation {
			if values := r.Header.Values("Referer"); len(values) > 0 {
				referrer, err := url.Parse(r.Header.Get("Referer"))
				if len(values) != 1 || err != nil || referrer.User != nil || !equalOrigin(referrer, expected) {
					http.Error(w, "请求来源不正确", http.StatusForbidden)
					return
				}
			}
		}
		if err := csrf.Check(r); err != nil {
			http.Error(w, "请求来源不正确", http.StatusForbidden)
			return
		}
		if s.cfg.PublicOrigin != "" {
			// An unchanged mirror must not reinterpret 'self' as its own domain.
			w.Header().Set("Content-Security-Policy", browserCSP(s.cfg.PublicOrigin))
		}
		next.ServeHTTP(w, r)
	})
}

func browserCSP(source string) string {
	return "default-src " + source + "; script-src " + source + "; connect-src " + source +
		"; style-src " + source + " 'unsafe-inline'; img-src " + source + " data: blob: https:; object-src 'none'; base-uri 'none'; form-action " + source + "; frame-ancestors 'none'"
}
