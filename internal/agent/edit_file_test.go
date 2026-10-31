package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, root, name, content string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// runTool invokes Tools.Run the same way the agent loop does.
func runTool(t *testing.T, tools Tools, name string, args map[string]any) (string, bool) {
	t.Helper()
	raw := "{}"
	if args != nil {
		data, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(data)
	}
	return tools.Run(t.Context(), name, raw)
}

func TestEditFileReplacements(t *testing.T) {
	tests := []struct {
		name       string
		files      map[string]string
		path       string
		oldString  string
		newString  string
		replaceAll bool
		wantOK     bool
		wantOutput string
		wantParts  []string
		wantFiles  map[string]string
	}{
		{
			name:       "single replacement",
			files:      map[string]string{"a.txt": "hello world\n"},
			path:       "a.txt",
			oldString:  "world",
			newString:  "Mika",
			wantOK:     true,
			wantOutput: "edited a.txt (replaced 1)",
			wantFiles:  map[string]string{"a.txt": "hello Mika\n"},
		},
		{
			name:       "multiline old_string",
			files:      map[string]string{"a.txt": "a\nb\nc\n"},
			path:       "a.txt",
			oldString:  "a\nb",
			newString:  "X",
			wantOK:     true,
			wantOutput: "edited a.txt (replaced 1)",
			wantFiles:  map[string]string{"a.txt": "X\nc\n"},
		},
		{
			name:       "empty new_string deletes",
			files:      map[string]string{"a.txt": "keep\nremove\nkeep\n"},
			path:       "a.txt",
			oldString:  "remove\n",
			newString:  "",
			wantOK:     true,
			wantOutput: "edited a.txt (replaced 1)",
			wantFiles:  map[string]string{"a.txt": "keep\nkeep\n"},
		},
		{
			name:      "ambiguous without replace_all",
			files:     map[string]string{"a.txt": "x x\n"},
			path:      "a.txt",
			oldString: "x",
			newString: "y",
			wantOK:    false,
			wantParts: []string{"2 times", "replace_all"},
			wantFiles: map[string]string{"a.txt": "x x\n"},
		},
		{
			name:       "replace_all",
			files:      map[string]string{"a.txt": "x x\n"},
			path:       "a.txt",
			oldString:  "x",
			newString:  "y",
			replaceAll: true,
			wantOK:     true,
			wantOutput: "edited a.txt (replaced 2)",
			wantFiles:  map[string]string{"a.txt": "y y\n"},
		},
		{
			name:       "replace_all with one match",
			files:      map[string]string{"a.txt": "x\n"},
			path:       "a.txt",
			oldString:  "x",
			newString:  "y",
			replaceAll: true,
			wantOK:     true,
			wantOutput: "edited a.txt (replaced 1)",
			wantFiles:  map[string]string{"a.txt": "y\n"},
		},
		{
			name:       "old_string not found",
			files:      map[string]string{"a.txt": "abc"},
			path:       "a.txt",
			oldString:  "zzz",
			newString:  "y",
			wantOK:     false,
			wantOutput: "old_string not found in a.txt",
			wantFiles:  map[string]string{"a.txt": "abc"},
		},
		{
			name:       "empty old_string",
			files:      map[string]string{"a.txt": "abc"},
			path:       "a.txt",
			oldString:  "",
			newString:  "y",
			wantOK:     false,
			wantOutput: "old_string is empty",
			wantFiles:  map[string]string{"a.txt": "abc"},
		},
		{
			name:       "matching is case sensitive",
			files:      map[string]string{"a.txt": "Hello hello\n"},
			path:       "a.txt",
			oldString:  "hello",
			newString:  "hi",
			wantOK:     true,
			wantOutput: "edited a.txt (replaced 1)",
			wantFiles:  map[string]string{"a.txt": "Hello hi\n"},
		},
		{
			name:       "matches are non-overlapping",
			files:      map[string]string{"a.txt": "aaa\n"},
			path:       "a.txt",
			oldString:  "aa",
			newString:  "X",
			wantOK:     true,
			wantOutput: "edited a.txt (replaced 1)",
			wantFiles:  map[string]string{"a.txt": "Xa\n"},
		},
		{
			name:      "path escape",
			files:     map[string]string{"a.txt": "x\n"},
			path:      "../evil.txt",
			oldString: "x",
			newString: "y",
			wantOK:    false,
			wantParts: []string{"escapes workspace"},
		},
		{
			name:      "reserved .mika path",
			files:     map[string]string{"a.txt": "x\n"},
			path:      ".mika/state.json",
			oldString: "x",
			newString: "y",
			wantOK:    false,
			wantParts: []string{"reserved"},
		},
		{
			name:      "path is a directory",
			files:     map[string]string{"dir/x.txt": "x\n"},
			path:      "dir",
			oldString: "x",
			newString: "y",
			wantOK:    false,
			wantParts: []string{"path is a directory"},
		},
		{
			name:      "file does not exist",
			files:     map[string]string{"a.txt": "x\n"},
			path:      "missing.txt",
			oldString: "x",
			newString: "y",
			wantOK:    false,
			wantParts: []string{"file does not exist: missing.txt"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tools := Tools{Workspace: root}
			for name, content := range tc.files {
				writeTestFile(t, root, name, content)
			}
			args := map[string]any{
				"path":       tc.path,
				"old_string": tc.oldString,
				"new_string": tc.newString,
			}
			if tc.replaceAll {
				args["replace_all"] = true
			}
			output, ok := runTool(t, tools, "edit_file", args)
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
			for name, want := range tc.wantFiles {
				got := readTestFile(t, filepath.Join(root, filepath.FromSlash(name)))
				if got != want {
					t.Fatalf("%s = %q, want %q", name, got, want)
				}
			}
		})
	}
}

func TestEditFileDoesNotCreateFiles(t *testing.T) {
	root := t.TempDir()
	tools := Tools{Workspace: root}
	output, ok := runTool(t, tools, "edit_file", map[string]any{
		"path":       "new.txt",
		"old_string": "x",
		"new_string": "y",
	})
	if ok {
		t.Fatalf("edit created a file: %q", output)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); err == nil {
		t.Fatal("edit_file created a missing file")
	}
}

func TestEditFilePreservesPermissions(t *testing.T) {
	root := t.TempDir()
	tools := Tools{Workspace: root}
	path := writeTestFile(t, root, "script.sh", "echo old\n")
	if err := os.Chmod(path, 0o751); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	output, ok := runTool(t, tools, "edit_file", map[string]any{
		"path":       "script.sh",
		"old_string": "old",
		"new_string": "new",
	})
	if !ok {
		t.Fatalf("edit failed: %q", output)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if before.Mode().Perm() != after.Mode().Perm() {
		t.Fatalf("permissions changed: %v -> %v", before.Mode().Perm(), after.Mode().Perm())
	}
	if got := readTestFile(t, path); got != "echo new\n" {
		t.Fatalf("content = %q", got)
	}
}

func TestEditFileRejectsOverOneMegabyte(t *testing.T) {
	t.Run("source over 1MB", func(t *testing.T) {
		root := t.TempDir()
		tools := Tools{Workspace: root}
		original := strings.Repeat("a", maxEditFileBytes+1)
		writeTestFile(t, root, "big.txt", original)
		output, ok := runTool(t, tools, "edit_file", map[string]any{
			"path":       "big.txt",
			"old_string": "a",
			"new_string": "b",
		})
		if ok {
			t.Fatalf("edited a file over 1MB: %q", output)
		}
		if !strings.Contains(output, "1MB") {
			t.Fatalf("output %q does not mention 1MB", output)
		}
		if got := readTestFile(t, filepath.Join(root, "big.txt")); got != original {
			t.Fatal("oversized file was modified")
		}
	})
	t.Run("result over 1MB", func(t *testing.T) {
		root := t.TempDir()
		tools := Tools{Workspace: root}
		original := strings.Repeat("a", maxEditFileBytes-100) + "MARKER"
		writeTestFile(t, root, "big.txt", original)
		output, ok := runTool(t, tools, "edit_file", map[string]any{
			"path":       "big.txt",
			"old_string": "MARKER",
			"new_string": strings.Repeat("b", 200),
		})
		if ok {
			t.Fatalf("edited a file into more than 1MB: %q", output)
		}
		if !strings.Contains(output, "exceeds 1MB") {
			t.Fatalf("output %q does not mention 1MB", output)
		}
		if got := readTestFile(t, filepath.Join(root, "big.txt")); got != original {
			t.Fatal("rejected edit modified the file")
		}
	})
}

func TestEditFileLeavesNoTempFiles(t *testing.T) {
	root := t.TempDir()
	tools := Tools{Workspace: root}
	writeTestFile(t, root, "a.txt", "hello\n")
	if output, ok := runTool(t, tools, "edit_file", map[string]any{
		"path":       "a.txt",
		"old_string": "hello",
		"new_string": "world",
	}); !ok {
		t.Fatalf("edit failed: %q", output)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "a.txt" {
			t.Fatalf("unexpected leftover file %q", entry.Name())
		}
	}
}

func TestEditFileRejectsBinary(t *testing.T) {
	root := t.TempDir()
	tools := Tools{Workspace: root}
	original := "hello\x00world"
	writeTestFile(t, root, "blob.bin", original)
	output, ok := runTool(t, tools, "edit_file", map[string]any{
		"path":       "blob.bin",
		"old_string": "hello",
		"new_string": "hi",
	})
	if ok {
		t.Fatalf("edited a binary file: %q", output)
	}
	if output != "file looks binary: blob.bin" {
		t.Fatalf("output = %q", output)
	}
	if got := readTestFile(t, filepath.Join(root, "blob.bin")); got != original {
		t.Fatal("binary file was modified")
	}
}

// Only a NUL byte in the sniff window marks a file as binary, matching search.
func TestEditFileAllowsNULBeyondSniffWindow(t *testing.T) {
	root := t.TempDir()
	tools := Tools{Workspace: root}
	prefix := strings.Repeat("a", searchBinarySniff)
	writeTestFile(t, root, "late.bin", prefix+"\x00MARKER\n")
	output, ok := runTool(t, tools, "edit_file", map[string]any{
		"path":       "late.bin",
		"old_string": "MARKER",
		"new_string": "done",
	})
	if !ok {
		t.Fatalf("edit failed: %q", output)
	}
	if got := readTestFile(t, filepath.Join(root, "late.bin")); got != prefix+"\x00done\n" {
		t.Fatalf("content = %q", got)
	}
}

func TestEditFileRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	tools := Tools{Workspace: root}
	target := writeTestFile(t, root, "target.txt", "hello\n")
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink not permitted: %v", err)
	}
	output, ok := runTool(t, tools, "edit_file", map[string]any{
		"path":       "link.txt",
		"old_string": "hello",
		"new_string": "bye",
	})
	if ok {
		t.Fatalf("edited a symlink: %q", output)
	}
	if !strings.Contains(output, "symlink") {
		t.Fatalf("output = %q, want a symlink error", output)
	}
	if got := readTestFile(t, target); got != "hello\n" {
		t.Fatalf("target changed through the symlink: %q", got)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink was replaced by a regular file")
	}
}
