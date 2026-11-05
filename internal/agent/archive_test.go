package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateArchiveRoundTrip(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"报告/说明.txt":        "中文说明\n",
		"报告/data.bin":      "\x00\xff\x01",
		"报告/.mika/private": "internal state",
		"报告/.git/config":   "repository credentials",
		"unrelated.txt":    "not a deliverable",
	}
	for name, contents := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "报告", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	tools := Tools{Workspace: root}
	output, ok := tools.Run(t.Context(), "create_archive", `{"path":"交付/结果 (1).zip","paths":["报告","报告/说明.txt"]}`)
	if !ok {
		t.Fatal(output)
	}
	var result archiveResult
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatal(err)
	}
	if result.Path != "交付/结果 (1).zip" || result.FileCount != 2 || result.Size <= 0 || result.Size > maxArchiveBytes {
		t.Fatalf("unexpected archive result: %+v", result)
	}
	if !strings.Contains(result.MarkdownLink, "/workspace/%E4%BA%A4%E4%BB%98/%E7%BB%93%E6%9E%9C%20%281%29.zip") {
		t.Fatalf("download link does not encode the path: %s", result.MarkdownLink)
	}
	archive, err := zip.OpenReader(filepath.Join(root, filepath.FromSlash(result.Path)))
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	if len(archive.File) != 4 { // Two files and two directories, with overlap deduplicated.
		t.Fatalf("archive entries = %d", len(archive.File))
	}
	for _, entry := range archive.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		reader, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		reader.Close()
		want, exists := files[entry.Name]
		if err != nil || !exists || archivePrivatePath(entry.Name) || string(data) != want {
			t.Fatalf("unexpected archive contents: %q = %q (%v)", entry.Name, data, err)
		}
		original, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(entry.Name)))
		if err != nil || !bytes.Equal(original, data) {
			t.Fatalf("original file changed: %s", entry.Name)
		}
	}
}

func TestCreateArchiveFailuresLeaveNoPartialDelivery(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"missing source", `{"path":"result.zip","paths":["source.txt","missing"]}`},
		{"empty paths", `{"path":"result.zip","paths":[]}`},
		{"blank source", `{"path":"result.zip","paths":[""]}`},
		{"escape source", `{"path":"result.zip","paths":["../outside"]}`},
		{"escape output", `{"path":"../result.zip","paths":["source.txt"]}`},
		{"reserved source", `{"path":"result.zip","paths":[".mika"]}`},
		{"reserved output", `{"path":"nested/.mika/result.zip","paths":["source.txt"]}`},
		{"git output", `{"path":".git/result.zip","paths":["source.txt"]}`},
		{"invalid extension", `{"path":"result.tar","paths":["source.txt"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			os.WriteFile(filepath.Join(root, "source.txt"), []byte("source"), 0o644)
			os.Mkdir(filepath.Join(root, ".mika"), 0o755)
			tools := Tools{Workspace: root}
			if output, ok := tools.Run(t.Context(), "create_archive", tc.raw); ok {
				t.Fatalf("unexpected success: %s", output)
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if entry.Name() != "source.txt" && entry.Name() != ".mika" {
					t.Fatalf("failed packaging left an artifact: %s", entry.Name())
				}
			}
		})
	}
}

func TestCreateArchiveKeepsEarlierDeliveryAndHonorsCancellation(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "source.txt"), []byte("source"), 0o644)
	tools := Tools{Workspace: root}
	if output, ok := tools.Run(t.Context(), "create_archive", `{"path":"result.zip","paths":["source.txt"]}`); !ok {
		t.Fatal(output)
	}
	before, err := os.ReadFile(filepath.Join(root, "result.zip"))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, "source.txt"), []byte("changed"), 0o644)
	if _, ok := tools.Run(t.Context(), "create_archive", `{"path":"result.zip","paths":["source.txt"]}`); ok {
		t.Fatal("overwrote an earlier delivery")
	}
	after, _ := os.ReadFile(filepath.Join(root, "result.zip"))
	if !bytes.Equal(before, after) {
		t.Fatal("earlier delivery changed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, ok := tools.Run(ctx, "create_archive", `{"path":"cancelled.zip","paths":["source.txt"]}`); ok {
		t.Fatal("ignored cancellation")
	}
	if _, err := os.Stat(filepath.Join(root, "cancelled.zip")); !os.IsNotExist(err) {
		t.Fatal("cancelled delivery was published")
	}
	var buf bytes.Buffer
	writer := &archiveWriter{ctx: t.Context(), dst: &buf, limit: 3}
	if _, err := writer.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte("d")); err == nil || buf.String() != "abc" {
		t.Fatal("archive writer exceeded the size limit")
	}
}

func TestCreateArchiveRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "source.txt"), []byte("source"), 0o644)
	if err := os.Symlink(filepath.Join(root, "source.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	tools := Tools{Workspace: root}
	if output, ok := tools.Run(t.Context(), "create_archive", `{"path":"result.zip","paths":["."]}`); ok {
		t.Fatalf("archived a symlink: %s", output)
	}
	if _, err := os.Stat(filepath.Join(root, "result.zip")); !os.IsNotExist(err) {
		t.Fatal("failed delivery was published")
	}
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dir", "file.txt"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "dir"), filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"path":"nested.zip","paths":["alias/file.txt"]}`,
		`{"path":"alias/result.zip","paths":["source.txt"]}`,
	} {
		if output, ok := tools.Run(t.Context(), "create_archive", raw); ok {
			t.Fatalf("accepted a symlink in a parent path: %s", output)
		}
	}
}

func TestWorkModeArchiveDeliveryThroughToolLoop(t *testing.T) {
	var calls int
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var request struct {
			Messages []oaiMessage     `json:"messages"`
			Tools    []map[string]any `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if !strings.Contains(*request.Messages[0].Content, workModePrompt) {
			t.Error("missing work mode delivery instructions")
		}
		switch calls {
		case 1:
			io.WriteString(w, `{"choices":[{"message":{"tool_calls":[{"id":"write","function":{"name":"write_file","arguments":"{\"path\":\"report.txt\",\"content\":\"finished\"}"}}]}}]}`)
		case 2:
			io.WriteString(w, `{"choices":[{"message":{"tool_calls":[{"id":"zip","function":{"name":"create_archive","arguments":"{\"path\":\"report.zip\",\"paths\":[\"report.txt\"]}"}}]}}]}`)
		default:
			last := request.Messages[len(request.Messages)-1]
			var result archiveResult
			if last.Role != "tool" || last.Content == nil || json.Unmarshal([]byte(*last.Content), &result) != nil || result.FileCount != 1 {
				t.Error("model did not receive successful archive result")
			}
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": result.MarkdownLink}}}})
		}
	}))
	defer llm.Close()
	a := testAgent(t, llm.URL, 5)
	a.runTurn(t.Context(), "生成并交付报告")
	if calls != 3 {
		t.Fatalf("model calls = %d", calls)
	}
	archive, err := zip.OpenReader(filepath.Join(a.cfg.Workspace, "report.zip"))
	if err != nil {
		t.Fatal(err)
	}
	archive.Close()
	for _, mode := range []string{"", "work", "code"} {
		a.cfg.Mode = mode
		var offered bool
		for _, schema := range a.availableTools() {
			if schema["function"].(map[string]any)["name"] == "create_archive" {
				offered = true
			}
		}
		if offered != (mode != "code") || strings.Contains(systemPromptForSession(mode), workModePrompt) != (mode != "code") {
			t.Fatalf("delivery instructions or tools offered in wrong mode: %q", mode)
		}
	}
}
