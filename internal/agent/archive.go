package agent

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxArchiveBytes      = 32 << 20 // Matches the host download limit.
	maxArchiveInputBytes = 256 << 20
	maxArchiveEntries    = 10000
)

var createArchiveSchema = toolSchema("create_archive", "Package finished deliverable files or directories into a ZIP under /workspace. Keeps paths relative to the workspace and preserves original files. Skips .mika and .git directories; rejects symbolic links and special files. Maximum 10000 entries, 256MB input and 32MB ZIP. Returns path, file_count, size and markdown_link; copy markdown_link into your final answer for direct download.", map[string]any{
	"path":  map[string]any{"type": "string", "description": "New descriptive .zip output path relative to /workspace; use a distinct filename for each delivery"},
	"paths": map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "string"}, "description": "Explicit workspace paths of finished files or directories to deliver"},
}, "path", "paths")

func (t Tools) createArchive(ctx context.Context, path string, paths []string) (string, bool) {
	result, err := t.writeArchive(ctx, path, paths)
	if err != nil {
		return err.Error(), false
	}
	data, err := json.Marshal(result)
	if err != nil {
		return err.Error(), false
	}
	return string(data), true
}

type archiveResult struct {
	Path         string `json:"path"`
	FileCount    int    `json:"file_count"`
	Size         int64  `json:"size"`
	MarkdownLink string `json:"markdown_link"`
}

func (t Tools) writeArchive(ctx context.Context, path string, paths []string) (archiveResult, error) {
	var result archiveResult
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if strings.TrimSpace(path) == "" || !strings.EqualFold(filepath.Ext(path), ".zip") {
		return result, fmt.Errorf("output path must end in .zip")
	}
	if len(paths) == 0 {
		return result, fmt.Errorf("paths must contain at least one deliverable")
	}
	dest, err := t.resolve(path)
	if err != nil {
		return result, err
	}
	root, err := filepath.Abs(t.Workspace)
	if err != nil {
		return result, err
	}
	result.Path, err = filepath.Rel(root, dest)
	if err != nil || archivePrivatePath(result.Path) {
		return result, fmt.Errorf("output path is reserved")
	}
	if err := archiveNoSymlinks(root, dest); err != nil {
		return result, err
	}
	// Do not replace earlier deliveries or follow an output symlink.
	if _, err := os.Lstat(dest); err == nil {
		return result, fmt.Errorf("output already exists; choose a new archive filename")
	} else if !os.IsNotExist(err) {
		return result, err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return result, err
	}
	file, err := os.CreateTemp(filepath.Dir(dest), ".mika-archive-*.tmp")
	if err != nil {
		return result, err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	output := &archiveWriter{ctx: ctx, dst: file, limit: maxArchiveBytes}
	zw := zip.NewWriter(output)
	defer zw.Close()
	seen := make(map[string]bool)
	var inputBytes int64
	for _, source := range paths {
		if strings.TrimSpace(source) == "" {
			return result, fmt.Errorf("source path is empty")
		}
		full, err := t.resolve(source)
		if err != nil {
			return result, err
		}
		if err := archiveNoSymlinks(root, full); err != nil {
			return result, err
		}
		err = filepath.WalkDir(full, func(current string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			rel, err := filepath.Rel(root, current)
			if err != nil {
				return err
			}
			if archivePrivatePath(rel) {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if current == file.Name() || current == dest || rel == "." || seen[rel] {
				return nil
			}
			// Recheck each descendant before opening it; never archive symlink targets.
			if _, err := t.resolve(rel); err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.IsDir() && !info.Mode().IsRegular() {
				return fmt.Errorf("cannot archive symbolic link or special file: %s", rel)
			}
			seen[rel] = true
			if len(seen) > maxArchiveEntries {
				return fmt.Errorf("archive exceeds 10000 entries")
			}
			header, err := zip.FileInfoHeader(info)
			if err != nil {
				return err
			}
			header.Name = filepath.ToSlash(rel)
			if info.IsDir() {
				header.Name += "/"
			} else {
				header.Method = zip.Deflate
			}
			writer, err := zw.CreateHeader(header)
			if err != nil || info.IsDir() {
				return err
			}
			input, err := os.Open(current)
			if err != nil {
				return err
			}
			n, copyErr := io.Copy(&archiveWriter{ctx: ctx, dst: writer, limit: maxArchiveInputBytes - inputBytes}, input)
			closeErr := input.Close()
			inputBytes += n
			if copyErr != nil {
				return fmt.Errorf("archive input failed (256MB total limit): %w", copyErr)
			}
			if closeErr != nil {
				return closeErr
			}
			result.FileCount++
			return nil
		})
		if err != nil {
			return result, err
		}
	}
	if result.FileCount == 0 {
		return result, fmt.Errorf("no deliverable files found")
	}
	if err := zw.Close(); err != nil {
		return result, err
	}
	if err := file.Close(); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := os.Rename(file.Name(), dest); err != nil {
		return result, err
	}
	result.Path = filepath.ToSlash(result.Path)
	result.Size = output.written
	parts := strings.Split(result.Path, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	result.MarkdownLink = "[下载压缩包](/workspace/" + strings.Join(parts, "/") + ")"
	return result, nil
}

func archivePrivatePath(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == ".mika" || part == ".git" {
			return true
		}
	}
	return false
}

// A selected file can hide a symlink in a parent directory. WalkDir only sees
// the selected subtree, so inspect the ancestors too, including output parents.
func archiveNoSymlinks(root, path string) error {
	for path != root {
		info, err := os.Lstat(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("cannot archive through a symbolic link: %s", path)
		}
		parent := filepath.Dir(path)
		if parent == path {
			return fmt.Errorf("path escapes workspace")
		}
		path = parent
	}
	return nil
}

// Bound both compressed output and total input while honoring cancellation.
type archiveWriter struct {
	ctx     context.Context
	dst     io.Writer
	limit   int64
	written int64
}

func (w *archiveWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > w.limit-w.written {
		return 0, fmt.Errorf("archive size limit exceeded")
	}
	n, err := w.dst.Write(p)
	w.written += int64(n)
	return n, err
}
