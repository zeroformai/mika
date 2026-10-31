package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWithinRejectsParents(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"..", filepath.Join("..", "outside"), filepath.Join(root, "..", "outside")} {
		if _, err := Within(root, name); err == nil {
			t.Fatalf("Within(%q) succeeded", name)
		}
	}
}

func TestWithinAllowsChild(t *testing.T) {
	root := t.TempDir()
	got, err := Within(root, filepath.Join("sub", "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "sub", "file.txt")
	if got != want {
		t.Fatalf("got %s want %s", got, want)
	}
	if _, err := Within(root, "."); err != nil {
		t.Fatal(err)
	}
}

func TestWithinRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("symlink not permitted")
	}
	if _, err := Within(root, filepath.Join("link", "file.txt")); err == nil {
		t.Fatal("symlink escape was allowed")
	}
}
