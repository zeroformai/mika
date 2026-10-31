package agent

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateKeepsShortText(t *testing.T) {
	if got := truncate("abc", 10); got != "abc" {
		t.Fatalf("got %q", got)
	}
}

func TestTruncateKeepsUTF8(t *testing.T) {
	input := strings.Repeat("中", 8)
	got := truncate(input, 4)
	if !utf8.ValidString(got) {
		t.Fatalf("invalid utf-8 %q", got)
	}
	if len(got) >= len(input) {
		t.Fatalf("not truncated: %q", got)
	}
	if !strings.Contains(got, "[truncated]") {
		t.Fatalf("missing marker %q", got)
	}
}
