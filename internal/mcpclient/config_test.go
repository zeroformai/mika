package mcpclient

import (
	"strings"
	"testing"
)

func TestParseConfig(t *testing.T) {
	cfg, err := Parse([]byte(`{"mcpServers":{"local":{"command":"server","args":["--stdio"],"env":{"KEY":"value"}},"remote":{"url":"https://example.com/mcp","headers":{"Authorization":"Bearer token"}},"off":{"disabled":true}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Servers["local"].Type != "stdio" || cfg.Servers["remote"].Type != "http" || !cfg.Servers["off"].Disabled {
		t.Fatalf("transport inference: %#v", cfg)
	}
	for _, raw := range []string{
		`null`, `[]`, `{} {}`, `{"mcpServers":null}`,
		`{"mcpServers":{"bad name":{"command":"x"}}}`,
		`{"mcpServers":{"x":{"command":"x","url":"https://example.com"}}}`,
		`{"mcpServers":{"x":{"type":"sse","url":"https://example.com"}}}`,
		`{"mcpServers":{"x":{"url":"file:///tmp/x"}}}`,
		`{"mcpServers":{"x":{"url":"https://user:password@example.com"}}}`,
		`{"mcpServers":{"x":{"url":"https://example.com","headers":{"Accept":"x"}}}}`,
		`{"mcpServers":{"x":{"url":"https://example.com","headers":{"X-Key":"x\r\ny"}}}}`,
		`{"mcpServers":{"x":{"command":"x","timeoutSeconds":-1}}}`,
		`{"mcpServers":{"x":{"command":"x","timeoutSeconds":7201}}}`,
		`{"mcpServers":{"x":{"command":"x","typo":true}}}`,
		strings.Repeat(" ", maxConfigBytes) + `{}`,
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("accepted invalid config: %.120s", raw)
		}
	}
}
