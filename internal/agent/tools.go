package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"mika/internal/protocol"
	"mika/internal/websearch"
)

// Tools runs the container-local shell and file operations.
type Tools struct {
	Workspace string
	Timeout   time.Duration
	Limit     int
	WebSearch func(context.Context, websearch.Request) (websearch.Response, error)
}

func (t Tools) Run(ctx context.Context, name, raw string) (string, bool) {
	limit := t.Limit
	if limit <= 0 {
		limit = protocol.OutputLimitBytes
	}
	var args struct {
		Command    string   `json:"command"`
		Path       string   `json:"path"`
		Paths      []string `json:"paths"`
		Content    string   `json:"content"`
		ResultID   string   `json:"result_id"`
		Offset     int64    `json:"offset"`
		Limit      int      `json:"limit"`
		OldString  string   `json:"old_string"`
		NewString  string   `json:"new_string"`
		ReplaceAll bool     `json:"replace_all"`
		Pattern    string   `json:"pattern"`
		Include    string   `json:"include"`
		MaxResults int      `json:"max_results"`
		Query      string   `json:"query"`
	}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			return truncate(err.Error(), limit), false
		}
	}

	var (
		output string
		ok     bool
	)
	switch name {
	case "bash":
		output, ok = t.bash(ctx, args.Command)
	case "read_file":
		output, ok = t.readFileRange(args.Path, args.Offset, args.Limit)
	case "read_tool_result":
		var path string
		path, err := t.resultPath(args.ResultID)
		if err != nil {
			return err.Error(), false
		}
		pageLimit := args.Limit
		if pageLimit == 0 {
			pageLimit = 1500
		}
		if pageLimit < 1 || pageLimit > 1500 {
			return "limit must be between 1 and 1500 bytes", false
		}
		output, ok = readTextRange(path, args.Offset, pageLimit)
	case "write_file":
		output, ok = t.writeFile(args.Path, args.Content)
	case "edit_file":
		output, ok = t.editFile(args.Path, args.OldString, args.NewString, args.ReplaceAll)
	case "create_archive":
		output, ok = t.createArchive(ctx, args.Path, args.Paths)
	case "search":
		output, ok = t.search(args.Pattern, args.Path, args.Include, args.MaxResults)
	case "web_search":
		input := websearch.Request{Query: args.Query, MaxResults: args.MaxResults}
		if err := input.Validate(); err != nil {
			return err.Error(), false
		}
		if t.WebSearch == nil {
			return "web search proxy is not configured", false
		}
		result, err := t.WebSearch(ctx, input)
		if err != nil {
			return truncate(err.Error(), limit), false
		}
		data, err := json.Marshal(result)
		if err != nil {
			return "cannot encode search results", false
		}
		output, ok = string(data), true
	case "list_dir":
		path := args.Path
		if path == "" {
			path = "."
		}
		output, ok = t.listDir(path)
	default:
		output, ok = "unknown tool "+name, false
	}
	return truncate(output, limit), ok
}

func (t Tools) bash(ctx context.Context, command string) (string, bool) {
	command = strings.TrimSpace(command)
	if command == "" {
		return "command is empty", false
	}
	if _, err := exec.LookPath("bash"); err != nil {
		return "bash is not available", false
	}
	timeout := t.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "bash", "-c", command)
	cmd.Dir = t.Workspace
	cmd.Env = []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=" + t.Workspace,
		"LANG=C.UTF-8",
		"TERM=xterm",
	}
	limit := t.Limit
	if limit <= 0 {
		limit = protocol.OutputLimitBytes
	}
	// Drain both pipes completely, but retain only enough bytes for the final
	// preview and its truncation marker. Verbose commands must not grow memory
	// without bound or fail with a broken pipe when the preview is full.
	stdout := cappedOutput{limit: limit + 1}
	stderr := cappedOutput{limit: limit + 1}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return joinOutput(stdout.String(), stderr.String(), err), err == nil
}

type cappedOutput struct {
	data  []byte
	limit int
}

func (b *cappedOutput) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := b.limit - len(b.data); remaining > 0 {
		b.data = append(b.data, p[:min(n, remaining)]...)
	}
	return n, nil
}

func (b *cappedOutput) String() string { return string(b.data) }

func (t Tools) readFile(path string) (string, bool) {
	return t.readFileRange(path, 0, 0)
}

func (t Tools) readFileRange(path string, offset int64, limit int) (string, bool) {
	if strings.TrimSpace(path) == "" {
		return "path is empty", false
	}
	full, err := t.resolve(path)
	if err != nil {
		return err.Error(), false
	}
	if limit == 0 {
		limit = 6000
	}
	if limit < 1 || limit > 24000 {
		return "limit must be between 1 and 24000 bytes", false
	}
	return readTextRange(full, offset, limit)
}

// Read a bounded page, adjusting byte boundaries so UTF-8 characters stay intact.
func readTextRange(path string, offset int64, limit int) (string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return err.Error(), false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err.Error(), false
	}
	if info.IsDir() {
		return "path is a directory", false
	}
	if offset < 0 || offset > info.Size() {
		return "offset is outside the file", false
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return err.Error(), false
	}
	buf := make([]byte, limit+utf8.UTFMax)
	n, err := io.ReadFull(file, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err.Error(), false
	}
	start := 0
	for start < n && !utf8.RuneStart(buf[start]) {
		start++
	}
	end := min(n, start+limit)
	for end > start && end < n && !utf8.RuneStart(buf[end]) {
		end--
	}
	if end == start && start < n {
		_, size := utf8.DecodeRune(buf[start:n])
		end = start + size
	}
	content := strings.ToValidUTF8(string(buf[start:end]), "�")
	if offset == 0 && int64(end) == info.Size() {
		return content, true
	}
	return fmt.Sprintf("[bytes %d..%d of %d; next_offset=%d]\n%s", offset+int64(start), offset+int64(end), info.Size(), offset+int64(end), content), true
}

func (t Tools) writeFile(path, content string) (string, bool) {
	if strings.TrimSpace(path) == "" {
		return "path is empty", false
	}
	if len(content) > 1<<20 {
		return "content exceeds 1MB", false
	}
	full, err := t.resolve(path)
	if err != nil {
		return err.Error(), false
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err.Error(), false
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		return err.Error(), false
	}
	return "wrote " + filepath.ToSlash(path), true
}

func (t Tools) listDir(path string) (string, bool) {
	full, err := t.resolve(path)
	if err != nil {
		return err.Error(), false
	}
	info, err := os.Stat(full)
	if err != nil {
		return err.Error(), false
	}
	if !info.IsDir() {
		return "path is not a directory", false
	}
	entries, err := os.ReadDir(full)
	if err != nil {
		return err.Error(), false
	}
	if len(entries) == 0 {
		return "(empty)", true
	}
	var b strings.Builder
	for _, entry := range entries {
		if Reserved(entry.Name()) {
			continue
		}
		kind := "file"
		if entry.IsDir() {
			kind = "dir"
		}
		fmt.Fprintf(&b, "%s\t%s\n", kind, entry.Name())
	}
	if b.Len() == 0 {
		return "(empty)", true
	}
	return strings.TrimRight(b.String(), "\n"), true
}

func (t Tools) resolve(path string) (string, error) {
	root, err := filepath.Abs(t.Workspace)
	if err != nil {
		return "", err
	}
	full, err := Within(root, path)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, full)
	if err != nil {
		return "", err
	}
	if Reserved(rel) {
		return "", fmt.Errorf("path is reserved")
	}
	return full, nil
}

func joinOutput(stdout, stderr string, err error) string {
	var b strings.Builder
	if stdout != "" {
		b.WriteString(stdout)
	}
	if stderr != "" {
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteByte('\n')
		}
		b.WriteString(stderr)
	}
	if err != nil {
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteByte('\n')
		}
		b.WriteString(err.Error())
	}
	if b.Len() == 0 {
		return "(no output)"
	}
	return b.String()
}
