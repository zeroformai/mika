package agent

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// searchOutputLines returns the match lines, dropping trailing limit notes.
func searchOutputLines(output string) []string {
	lines := strings.Split(output, "\n")
	for len(lines) > 0 && strings.HasPrefix(lines[len(lines)-1], "[") {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func repeatedLines(prefix string, n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "%s %d\n", prefix, i)
	}
	return b.String()
}

func TestSearch(t *testing.T) {
	tests := []struct {
		name          string
		files         map[string]string
		pattern       string
		path          string
		include       string
		maxResults    int
		wantOK        bool
		wantOutput    string
		wantParts     []string
		wantLines     []string
		wantLineCount int
	}{
		{
			name: "recursive hits with line numbers",
			files: map[string]string{
				"a.txt":    "zero\nTODO one\n",
				"sub/b.go": "package b\n// TODO two\n",
			},
			pattern:   "TODO",
			wantOK:    true,
			wantLines: []string{"a.txt:2: TODO one", "sub/b.go:2: // TODO two"},
		},
		{
			name: "path is a single file",
			files: map[string]string{
				"a.txt":    "TODO a\n",
				"sub/b.go": "package b\n// TODO two\n",
			},
			pattern:   "TODO",
			path:      "sub/b.go",
			wantOK:    true,
			wantLines: []string{"sub/b.go:2: // TODO two"},
		},
		{
			name: "include glob filters by file name",
			files: map[string]string{
				"a.txt":    "TODO text\n",
				"b.go":     "TODO go\n",
				"sub/c.go": "TODO c\n",
			},
			pattern:   "TODO",
			include:   "*.go",
			wantOK:    true,
			wantLines: []string{"b.go:1: TODO go", "sub/c.go:1: TODO c"},
		},
		{
			name:       "no matches",
			files:      map[string]string{"a.txt": "hello\n"},
			pattern:    "TODO",
			wantOK:     true,
			wantOutput: "no matches",
		},
		{
			name:      "invalid regex",
			files:     map[string]string{"a.txt": "x\n"},
			pattern:   "[",
			wantOK:    false,
			wantParts: []string{"invalid pattern:"},
		},
		{
			name:      "invalid include",
			files:     map[string]string{"a.txt": "x\n"},
			pattern:   "x",
			include:   "[",
			wantOK:    false,
			wantParts: []string{"invalid include:"},
		},
		{
			name:      "empty pattern",
			files:     map[string]string{"a.txt": "x\n"},
			pattern:   "",
			wantOK:    false,
			wantParts: []string{"pattern is empty"},
		},
		{
			name:          "max_results truncates with note",
			files:         map[string]string{"hits.txt": "match 1\nmatch 2\nmatch 3\n"},
			pattern:       "match",
			maxResults:    2,
			wantOK:        true,
			wantLines:     []string{"hits.txt:1: match 1", "hits.txt:2: match 2"},
			wantLineCount: 2,
			wantParts:     []string{"[showing 2 of at least 3 matches; narrow path/include or raise max_results]"},
		},
		{
			name:          "default max_results is 100",
			files:         map[string]string{"many.txt": repeatedLines("hit", 150)},
			pattern:       "hit",
			wantOK:        true,
			wantLineCount: 100,
			wantParts:     []string{"[showing 100 of at least 101 matches"},
		},
		{
			name:          "max_results capped at 200",
			files:         map[string]string{"many.txt": repeatedLines("hit", 300)},
			pattern:       "hit",
			maxResults:    500,
			wantOK:        true,
			wantLineCount: 200,
			wantParts:     []string{"[showing 200 of at least 201 matches"},
		},
		{
			name: "binary file is skipped",
			files: map[string]string{
				"bin.dat":  "needle\x00needle\n",
				"text.txt": "needle\n",
			},
			pattern:   "needle",
			wantOK:    true,
			wantLines: []string{"text.txt:1: needle"},
		},
		{
			name: "reserved and git directories are skipped",
			files: map[string]string{
				".mika/secret.txt": "needle\n",
				".git/config":      "needle\n",
				"ok.txt":           "needle\n",
			},
			pattern:   "needle",
			wantOK:    true,
			wantLines: []string{"ok.txt:1: needle"},
		},
		{
			name:      "path escape",
			files:     map[string]string{"a.txt": "needle\n"},
			pattern:   "needle",
			path:      "../outside",
			wantOK:    false,
			wantParts: []string{"escapes workspace"},
		},
		{
			name: "files over 1MB are skipped",
			files: map[string]string{
				"big.txt":   strings.Repeat("x", maxSearchFileBytes) + "needle\n",
				"small.txt": "needle\n",
			},
			pattern:   "needle",
			wantOK:    true,
			wantLines: []string{"small.txt:1: needle"},
		},
		{
			name:      "CRLF lines are trimmed",
			files:     map[string]string{"a.txt": "x\r\n  needle here  \r\n"},
			pattern:   "needle",
			wantOK:    true,
			wantLines: []string{"a.txt:2: needle here"},
		},
		{
			name:      "root path must be a file or directory",
			files:     map[string]string{"a.txt": "needle\n"},
			pattern:   "needle",
			path:      "missing",
			wantOK:    false,
			wantParts: []string{"missing"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tools := Tools{Workspace: root}
			for name, content := range tc.files {
				writeTestFile(t, root, name, content)
			}
			args := map[string]any{"pattern": tc.pattern}
			if tc.path != "" {
				args["path"] = tc.path
			}
			if tc.include != "" {
				args["include"] = tc.include
			}
			if tc.maxResults != 0 {
				args["max_results"] = tc.maxResults
			}
			output, ok := runTool(t, tools, "search", args)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (output %q)", ok, tc.wantOK, output)
			}
			if tc.wantOutput != "" && output != tc.wantOutput {
				t.Fatalf("output = %q, want %q", output, tc.wantOutput)
			}
			for _, part := range tc.wantParts {
				if !strings.Contains(output, part) {
					t.Fatalf("output %q does not contain %q", output, part)
				}
			}
			lines := searchOutputLines(output)
			if tc.wantLines != nil {
				if strings.Join(lines, "\n") != strings.Join(tc.wantLines, "\n") {
					t.Fatalf("matches = %q, want %q", lines, tc.wantLines)
				}
			}
			if tc.wantLineCount > 0 && len(lines) != tc.wantLineCount {
				t.Fatalf("got %d match lines, want %d", len(lines), tc.wantLineCount)
			}
		})
	}
}

func TestSearchTruncatesLongLines(t *testing.T) {
	root := t.TempDir()
	tools := Tools{Workspace: root}
	writeTestFile(t, root, "long.txt", "needle"+strings.Repeat("é", 300)+"\n")
	output, ok := runTool(t, tools, "search", map[string]any{"pattern": "needle"})
	if !ok {
		t.Fatalf("search failed: %q", output)
	}
	line := strings.TrimPrefix(output, "long.txt:1: ")
	if !strings.HasPrefix(line, "needleé") {
		t.Fatalf("unexpected line: %q", line)
	}
	if got := utf8.RuneCountInString(line); got != maxSearchLineRunes {
		t.Fatalf("line has %d runes, want %d", got, maxSearchLineRunes)
	}
	if !utf8.ValidString(line) {
		t.Fatal("truncation split a UTF-8 rune")
	}
}

func TestSearchLineNumbersAndSlashPaths(t *testing.T) {
	root := t.TempDir()
	tools := Tools{Workspace: root}
	writeTestFile(t, root, filepath.FromSlash("deep/nested/file.txt"), "alpha\nbeta\nneedle\n")
	output, ok := runTool(t, tools, "search", map[string]any{"pattern": "^needle$", "path": "deep"})
	if !ok {
		t.Fatalf("search failed: %q", output)
	}
	if output != "deep/nested/file.txt:3: needle" {
		t.Fatalf("output = %q", output)
	}
	if strings.Contains(output, "\\") {
		t.Fatalf("output contains a backslash path: %q", output)
	}
}

func TestSearchOutputIsTruncatedByRun(t *testing.T) {
	root := t.TempDir()
	tools := Tools{Workspace: root}
	var b strings.Builder
	for i := 0; i < 200; i++ {
		b.WriteString("needle " + strings.Repeat("x", maxSearchLineRunes-7) + "\n")
	}
	writeTestFile(t, root, "big.txt", b.String())
	output, ok := runTool(t, tools, "search", map[string]any{"pattern": "needle", "max_results": 200})
	if !ok {
		t.Fatalf("search failed: %q", output)
	}
	if !strings.HasSuffix(output, "…[truncated]") {
		t.Fatalf("search output was not truncated by Run (len %d)", len(output))
	}
	if limit := 32*1024 + len("\n…[truncated]"); len(output) > limit {
		t.Fatalf("truncated output is %d bytes, want at most %d", len(output), limit)
	}
}
