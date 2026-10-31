package host

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"mika/internal/agent"
)

const (
	filePreviewLimit = 256 << 10
	fileSniffLimit   = 8 << 10
)

const maxUploadBytes int64 = 32 << 20

// FileEntry is one workspace name shown in the web UI.
type FileEntry struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}

// FileList is a single directory level.
type FileList struct {
	Path    string      `json:"path"`
	Entries []FileEntry `json:"entries"`
}

// ListFiles reads one workspace directory from the host mount.
func ListFiles(root, rel string) (FileList, error) {
	dir, err := agent.Within(root, rel)
	if err != nil {
		return FileList{}, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return FileList{}, err
	}
	if !info.IsDir() {
		return FileList{}, fmt.Errorf("不是目录")
	}
	shown := ""
	if relative, err := filepath.Rel(root, dir); err == nil && relative != "." {
		shown = filepath.ToSlash(relative)
	}
	if agent.Reserved(shown) {
		return FileList{}, fmt.Errorf("路径不可用")
	}
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return FileList{}, err
	}
	entries := []FileEntry{}
	for _, entry := range dirEntries {
		if agent.Reserved(entry.Name()) {
			continue
		}
		kind := "file"
		var size int64
		if entry.IsDir() {
			kind = "dir"
		} else if info, err := entry.Info(); err == nil {
			size = info.Size()
		}
		entries = append(entries, FileEntry{Name: entry.Name(), Type: kind, Size: size})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Type != entries[j].Type {
			return entries[i].Type == "dir"
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return FileList{Path: shown, Entries: entries}, nil
}

// SaveUpload writes one file under relDir and rejects names that leave the workspace.
func SaveUpload(root, relDir, filename string, src io.Reader, limit int64) (FileEntry, error) {
	if limit <= 0 {
		limit = maxUploadBytes
	}
	name := filepath.Base(strings.TrimSpace(filename))
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return FileEntry{}, fmt.Errorf("文件名无效")
	}
	if agent.Reserved(name) || agent.Reserved(relDir) {
		return FileEntry{}, fmt.Errorf("路径不可用")
	}
	rel := name
	if relDir != "" && relDir != "." {
		rel = filepath.Join(relDir, name)
	}
	dest, err := agent.Within(root, rel)
	if err != nil {
		return FileEntry{}, fmt.Errorf("路径不可用")
	}
	if info, err := os.Lstat(dest); err == nil && info.IsDir() {
		return FileEntry{}, fmt.Errorf("已有同名目录")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return FileEntry{}, err
	}
	file, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return FileEntry{}, err
	}
	copied, copyErr := io.Copy(file, io.LimitReader(src, limit+1))
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.Remove(dest)
		return FileEntry{}, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dest)
		return FileEntry{}, closeErr
	}
	if copied > limit {
		_ = os.Remove(dest)
		return FileEntry{}, fmt.Errorf("文件超过 32MB")
	}
	return FileEntry{Name: name, Type: "file", Size: copied}, nil
}

// FilePreview is a bounded text view of one workspace file.
type FilePreview struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
	Text      string `json:"text,omitempty"`
}

// PreviewFile reads the start of a workspace file. A NUL in the first 8 KiB marks it binary.
func PreviewFile(root, rel string) (FilePreview, error) {
	full, info, err := workspaceFile(root, rel)
	if err != nil {
		return FilePreview{}, err
	}
	file, err := os.Open(full)
	if err != nil {
		return FilePreview{}, err
	}
	defer file.Close()
	buf := make([]byte, filePreviewLimit+1)
	n, readErr := io.ReadFull(file, buf)
	if readErr != nil && readErr != io.ErrUnexpectedEOF && readErr != io.EOF {
		return FilePreview{}, readErr
	}
	data := buf[:n]
	truncated := n > filePreviewLimit
	if truncated {
		data = data[:filePreviewLimit]
	}
	sniff := data
	if len(sniff) > fileSniffLimit {
		sniff = sniff[:fileSniffLimit]
	}
	preview := FilePreview{
		Path:      shownPath(root, full),
		Name:      info.Name(),
		Binary:    bytes.IndexByte(sniff, 0) >= 0,
		Truncated: truncated,
	}
	if !preview.Binary {
		preview.Text = string(data)
	}
	return preview, nil
}

// WriteDownload streams a workspace file as an attachment. Files above limit are refused before any body is written.
func WriteDownload(w http.ResponseWriter, root, rel string, limit int64) error {
	if limit <= 0 {
		limit = maxUploadBytes
	}
	full, info, err := workspaceFile(root, rel)
	if err != nil {
		return err
	}
	if info.Size() > limit {
		return fmt.Errorf("文件超过 32MB")
	}
	file, err := os.Open(full)
	if err != nil {
		return err
	}
	defer file.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", attachmentName(info.Name()))
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	_, err = io.Copy(w, io.LimitReader(file, limit))
	return err
}

func workspaceFile(root, rel string) (string, os.FileInfo, error) {
	rel = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "/")
	if rel == "" || rel == "." {
		return "", nil, fmt.Errorf("不是文件")
	}
	if reservedWorkspace(rel) {
		return "", nil, fmt.Errorf("路径不可用")
	}
	full, err := agent.Within(root, rel)
	if err != nil {
		return "", nil, fmt.Errorf("路径不可用")
	}
	info, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, fmt.Errorf("文件不存在")
		}
		return "", nil, err
	}
	if info.IsDir() {
		return "", nil, fmt.Errorf("不是文件")
	}
	return full, info, nil
}

func reservedWorkspace(rel string) bool {
	rel = filepath.ToSlash(filepath.Clean(rel))
	if agent.Reserved(rel) {
		return true
	}
	for _, part := range strings.Split(rel, "/") {
		if agent.Reserved(part) {
			return true
		}
	}
	return false
}

func shownPath(root, full string) string {
	relative, err := filepath.Rel(root, full)
	if err != nil || relative == "." {
		return ""
	}
	return filepath.ToSlash(relative)
}

func attachmentName(name string) string {
	quoted := strings.ReplaceAll(name, `"`, "")
	return "attachment; filename=\"" + quoted + "\"; filename*=UTF-8''" + url.PathEscape(name)
}
