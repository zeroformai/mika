package agent

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCappedOutputDrainsProcessPipes(t *testing.T) {
	if os.Getenv("MIKA_TEST_OUTPUT_HELPER") == "1" {
		chunk := strings.Repeat("x", 32<<10)
		for range 512 {
			_, _ = io.WriteString(os.Stdout, chunk)
			_, _ = io.WriteString(os.Stderr, chunk)
		}
		os.Exit(7)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCappedOutputDrainsProcessPipes$")
	cmd.Env = append(os.Environ(), "MIKA_TEST_OUTPUT_HELPER=1")
	stdout, stderr := cappedOutput{limit: 32769}, cappedOutput{limit: 32769}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 7 {
		t.Fatalf("process did not drain to original exit: %v", err)
	}
	if len(stdout.data) != stdout.limit || len(stderr.data) != stderr.limit || stdout.String() != strings.Repeat("x", stdout.limit) || stderr.String() != strings.Repeat("x", stderr.limit) {
		t.Fatalf("capture lengths: stdout=%d stderr=%d", len(stdout.data), len(stderr.data))
	}
}

func TestBashOutputCapture(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("task bash runs in Linux; Windows bash may be a WSL launcher")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	for _, tc := range []struct {
		name, command, want string
		limit               int
		ok                  bool
	}{
		{"empty", "true", "(no output)", 1024, true},
		{"streams", "printf out; printf err >&2", "out\nerr", 1024, true},
		{"failure", "printf out; printf err >&2; exit 7", "out\nerr\nexit status 7", 1024, false},
		{"large", "printf '%1000000s' x; printf '%1000000s' y >&2", strings.Repeat(" ", 1024) + "\n…[truncated]", 1024, true},
		{"large-failure", "printf '%1000000s' x; printf '%1000000s' y >&2; exit 7", strings.Repeat(" ", 1024) + "\n…[truncated]", 1024, false},
		{"utf8", "printf '你好世界'", "你\n…[truncated]", 4, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]string{"command": tc.command})
			output, ok := (Tools{Workspace: t.TempDir(), Limit: tc.limit}).Run(t.Context(), "bash", string(raw))
			if ok != tc.ok || output != tc.want || !utf8.ValidString(output) {
				t.Fatalf("ok=%v output=%q", ok, output)
			}
		})
	}
}
