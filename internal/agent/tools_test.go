package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteRejectsEscape(t *testing.T) {
	root := t.TempDir()
	tools := Tools{Workspace: root, Limit: 1024}
	output, ok := tools.Run(t.Context(), "write_file", `{"path":"../evil.txt","content":"x"}`)
	if ok {
		t.Fatal(output)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "evil.txt")); err == nil {
		t.Fatal("wrote outside the workspace")
	}
}
