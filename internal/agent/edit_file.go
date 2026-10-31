package agent

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// maxEditFileBytes caps both the file that is edited and the edited result.
const maxEditFileBytes = 1 << 20

// editFile replaces an exact string in an existing file. The write is atomic so
// a failed replacement never truncates or corrupts the original file.
func (t Tools) editFile(path, oldString, newString string, replaceAll bool) (string, bool) {
	if strings.TrimSpace(path) == "" {
		return "path is empty", false
	}
	if oldString == "" {
		return "old_string is empty", false
	}
	full, err := t.resolve(path)
	if err != nil {
		return err.Error(), false
	}
	// Lstat rejects a symlink explicitly: ReadFile would follow it, while the
	// atomic rename below would replace the link itself instead of its target.
	info, err := os.Lstat(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "file does not exist: " + filepath.ToSlash(path), false
		}
		return err.Error(), false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "path is a symlink; edit the target file instead", false
	}
	if info.IsDir() {
		return "path is a directory: " + filepath.ToSlash(path), false
	}
	if !info.Mode().IsRegular() {
		return "path is not a regular file: " + filepath.ToSlash(path), false
	}
	if info.Size() > maxEditFileBytes {
		return "file exceeds 1MB: " + filepath.ToSlash(path), false
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return err.Error(), false
	}
	if looksBinary(data) {
		return "file looks binary: " + filepath.ToSlash(path), false
	}
	content := string(data)
	count := strings.Count(content, oldString)
	switch {
	case count == 0:
		return "old_string not found in " + filepath.ToSlash(path), false
	case count > 1 && !replaceAll:
		return fmt.Sprintf("old_string appears %d times in %s; add more surrounding context or set replace_all=true", count, filepath.ToSlash(path)), false
	}

	updated := content
	if replaceAll {
		updated = strings.ReplaceAll(content, oldString, newString)
	} else {
		updated = strings.Replace(content, oldString, newString, 1)
	}
	if len(updated) > maxEditFileBytes {
		return "edited content exceeds 1MB", false
	}
	if err := writeFileAtomic(full, []byte(updated), info.Mode().Perm()); err != nil {
		return err.Error(), false
	}
	return fmt.Sprintf("edited %s (replaced %d)", filepath.ToSlash(path), count), true
}

// looksBinary reports whether the first 8KB of data contain a NUL byte, the
// same heuristic search uses to skip binary files.
func looksBinary(data []byte) bool {
	sniff := data
	if len(sniff) > searchBinarySniff {
		sniff = sniff[:searchBinarySniff]
	}
	return bytes.IndexByte(sniff, 0) >= 0
}

// writeFileAtomic writes data to a temporary file next to path, then renames it
// into place. Temporary files are removed when any step fails.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".mika-edit-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	discard := func() {
		tmp.Close()
		os.Remove(name)
	}
	if _, err := tmp.Write(data); err != nil {
		discard()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		discard()
		return err
	}
	if err := tmp.Sync(); err != nil {
		discard()
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
