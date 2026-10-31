// Package mcpclient connects the container agent to configured MCP tool servers.
package mcpclient

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Keep the serialized config below Linux's per-environment-variable limit.
const maxConfigBytes = 64 << 10

type Config struct {
	Servers map[string]ServerConfig `json:"mcpServers"`
}

type ServerConfig struct {
	Type           string            `json:"type,omitempty"`
	Command        string            `json:"command,omitempty"`
	Args           []string          `json:"args,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	URL            string            `json:"url,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	Disabled       bool              `json:"disabled,omitempty"`
	TimeoutSeconds int               `json:"timeoutSeconds,omitempty"`
}

func (s ServerConfig) timeout() time.Duration {
	if s.TimeoutSeconds == 0 {
		return 60 * time.Second
	}
	return time.Duration(s.TimeoutSeconds) * time.Second
}

var serverName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Parse accepts the common mcpServers format. Unknown fields fail early so a
// misspelled credential or transport option cannot silently change behavior.
func Parse(data []byte) (Config, error) {
	cfg := Config{Servers: map[string]ServerConfig{}}
	if len(bytes.TrimSpace(data)) == 0 {
		return cfg, nil
	}
	if len(data) > maxConfigBytes {
		return cfg, fmt.Errorf("MCP configuration exceeds 64KB")
	}
	if bytes.TrimSpace(data)[0] != '{' {
		return Config{}, fmt.Errorf("MCP configuration must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("invalid MCP configuration: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Config{}, fmt.Errorf("MCP configuration must contain one JSON object")
	}
	if cfg.Servers == nil {
		return Config{}, fmt.Errorf("MCP configuration requires an mcpServers object")
	}
	for _, name := range cfg.names() {
		s := cfg.Servers[name]
		if !serverName.MatchString(name) {
			return Config{}, fmt.Errorf("MCP server names must contain 1-64 ASCII letters, digits, underscores or hyphens")
		}
		if s.Disabled {
			continue
		}
		if s.Type == "" {
			s.Type = "stdio"
			if s.URL != "" {
				s.Type = "http"
			}
		}
		if s.TimeoutSeconds < 0 || s.TimeoutSeconds > 7200 {
			return Config{}, fmt.Errorf("MCP server %s: timeoutSeconds must be 0-7200", name)
		}
		switch s.Type {
		case "stdio":
			if strings.TrimSpace(s.Command) == "" || s.URL != "" || len(s.Headers) != 0 {
				return Config{}, fmt.Errorf("MCP server %s: stdio requires command and cannot use url or headers", name)
			}
			for key, value := range s.Env {
				if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, 0) {
					return Config{}, fmt.Errorf("MCP server %s: invalid environment variable", name)
				}
			}
		case "http", "streamable-http":
			u, err := url.Parse(s.URL)
			if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" {
				return Config{}, fmt.Errorf("MCP server %s: url must be an HTTP(S) URL without userinfo or fragment", name)
			}
			if s.Command != "" || len(s.Args) != 0 || len(s.Env) != 0 {
				return Config{}, fmt.Errorf("MCP server %s: HTTP cannot use command, args or env", name)
			}
			for key, value := range s.Headers {
				if !validHeaderName(key) || strings.ContainsAny(value, "\r\n\x00") {
					return Config{}, fmt.Errorf("MCP server %s: invalid HTTP header", name)
				}
				switch http.CanonicalHeaderKey(key) {
				case "Host", "Content-Type", "Accept", "Mcp-Session-Id", "Mcp-Protocol-Version":
					return Config{}, fmt.Errorf("MCP server %s: reserved HTTP header", name)
				}
			}
		default:
			return Config{}, fmt.Errorf("MCP server %s: type must be stdio or http (streamable-http)", name)
		}
		cfg.Servers[name] = s
	}
	return cfg, nil
}

func validHeaderName(key string) bool {
	if key == "" {
		return false
	}
	for _, c := range key {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", c)) {
			return false
		}
	}
	return true
}

// LoadFile leaves MCP disabled when the optional default file is absent.
func LoadFile(path string, optional bool) (Config, error) {
	f, err := os.Open(path)
	if optional && os.IsNotExist(err) {
		return Parse(nil)
	}
	if err != nil {
		return Config{}, fmt.Errorf("read MCP configuration: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return Config{}, err
	}
	return Parse(data)
}

func (c Config) names() []string {
	names := make([]string, 0, len(c.Servers))
	for name := range c.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
