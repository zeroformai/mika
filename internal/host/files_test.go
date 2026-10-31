package host

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveUploadKeepsFileInsideWorkspace(t *testing.T) {
	root := t.TempDir()
	entry, err := SaveUpload(root, "docs", "../outside.txt", strings.NewReader("hello"), 32)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Name != "outside.txt" || entry.Size != 5 {
		t.Fatalf("entry = %#v", entry)
	}
	got, err := os.ReadFile(filepath.Join(root, "docs", "outside.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello" {
		t.Fatalf("content = %q", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "outside.txt")); err == nil {
		t.Fatal("upload escaped the workspace")
	}
}

func TestSaveUploadRejectsReservedAndParent(t *testing.T) {
	root := t.TempDir()
	if _, err := SaveUpload(root, ".mika", "notes.txt", strings.NewReader("x"), 32); err == nil {
		t.Fatal("reserved directory was accepted")
	}
	if _, err := SaveUpload(root, "..", "notes.txt", strings.NewReader("x"), 32); err == nil {
		t.Fatal("parent directory was accepted")
	}
	if _, err := os.Stat(filepath.Join(root, ".mika", "notes.txt")); err == nil {
		t.Fatal("reserved file was written")
	}
}

func TestSaveUploadRejectsOversizedFile(t *testing.T) {
	root := t.TempDir()
	_, err := SaveUpload(root, "", "big.txt", strings.NewReader("abcdef"), 4)
	if err == nil {
		t.Fatal("oversized upload was accepted")
	}
	if _, statErr := os.Stat(filepath.Join(root, "big.txt")); !os.IsNotExist(statErr) {
		t.Fatal("oversized file was left behind")
	}
}

func TestPreviewFileReadsText(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := PreviewFile(root, "note.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "note.txt" || got.Path != "note.txt" || got.Text != "hello" || got.Binary || got.Truncated {
		t.Fatalf("preview = %#v", got)
	}
}

func TestPreviewFileRejectsReservedAndEscape(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".mika"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".mika", "secret.txt"), []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	if err := os.WriteFile(outside, []byte("out"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewFile(root, ".mika/secret.txt"); err == nil {
		t.Fatal("reserved file was readable")
	}
	if _, err := PreviewFile(root, "../outside.txt"); err == nil {
		t.Fatal("escaped path was readable")
	}
}

func TestPreviewFileMarksBinaryAndTruncation(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "blob.bin"), []byte{'a', 0, 'b'}, 0o644); err != nil {
		t.Fatal(err)
	}
	binary, err := PreviewFile(root, "blob.bin")
	if err != nil {
		t.Fatal(err)
	}
	if !binary.Binary || binary.Text != "" || binary.Truncated {
		t.Fatalf("binary = %#v", binary)
	}

	huge := strings.Repeat("x", filePreviewLimit+8)
	if err := os.WriteFile(filepath.Join(root, "long.txt"), []byte(huge), 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := PreviewFile(root, "long.txt")
	if err != nil {
		t.Fatal(err)
	}
	if text.Binary || !text.Truncated || text.Text != strings.Repeat("x", filePreviewLimit) {
		t.Fatalf("truncated len = %d binary = %v truncated = %v", len(text.Text), text.Binary, text.Truncated)
	}
}

func TestWriteDownloadRejectsOversizedFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "big.txt"), []byte("abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	err := WriteDownload(rec, root, "big.txt", 4)
	if err == nil {
		t.Fatal("oversized download was accepted")
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestWriteDownloadSendsAttachment(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := WriteDownload(rec, root, "note.txt", maxUploadBytes); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || rec.Body.String() != "hello" {
		t.Fatalf("status = %d body = %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Disposition"), "note.txt") {
		t.Fatalf("disposition = %q", rec.Header().Get("Content-Disposition"))
	}
}
