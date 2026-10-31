package agent

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	defaultSearchResults = 100
	maxSearchResults     = 200
	maxSearchFileBytes   = 1 << 20
	maxSearchFiles       = 2000
	maxSearchBytes       = 64 << 20
	maxSearchLineRunes   = 240
	searchBinarySniff    = 8 << 10
)

// searchScan accumulates matches while walking the workspace. It stops as soon
// as the result or scan limits are hit so no oversized string is built.
type searchScan struct {
	root      string
	include   string
	re        *regexp.Regexp
	max       int
	hits      []string
	files     int
	bytes     int64
	truncated bool // result limit hit; at least one more match exists
	stopped   bool // scan limit hit; the walk was cut short
	notes     []string
}

// search runs a Go regular expression over files under path and returns
// "relpath:line: trimmed text" matches.
func (t Tools) search(pattern, path, include string, maxResults int) (string, bool) {
	if strings.TrimSpace(pattern) == "" {
		return "pattern is empty", false
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "invalid pattern: " + err.Error(), false
	}
	if maxResults < 0 {
		return "max_results must be between 1 and 200", false
	}
	if maxResults == 0 {
		maxResults = defaultSearchResults
	}
	if maxResults > maxSearchResults {
		maxResults = maxSearchResults
	}
	include = strings.TrimSpace(include)
	if include != "" {
		if _, err := filepath.Match(include, ""); err != nil {
			return "invalid include: " + err.Error(), false
		}
	}
	target := strings.TrimSpace(path)
	if target == "" {
		target = "."
	}
	full, err := t.resolve(target)
	if err != nil {
		return err.Error(), false
	}
	info, err := os.Stat(full)
	if err != nil {
		return err.Error(), false
	}
	root, err := filepath.Abs(t.Workspace)
	if err != nil {
		return err.Error(), false
	}
	scan := &searchScan{
		root:    filepath.Clean(root),
		include: include,
		re:      re,
		max:     maxResults,
	}
	if !info.IsDir() {
		// An explicit file path is searched as-is; include only filters walks.
		scan.file(full, false)
		return scan.result()
	}

	err = filepath.WalkDir(full, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if p == full {
				return walkErr
			}
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if p != full && (d.Name() == ".mika" || d.Name() == ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		if scan.stopped || scan.truncated {
			return filepath.SkipAll
		}
		if !d.Type().IsRegular() {
			return nil // do not follow symlinks or special files
		}
		return scan.file(p, true)
	})
	if err != nil {
		return err.Error(), false
	}
	return scan.result()
}

// file scans one regular file and appends its matching lines.
func (s *searchScan) file(p string, filterInclude bool) error {
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	if filterInclude && s.include != "" {
		ok, err := filepath.Match(s.include, info.Name())
		if err != nil || !ok {
			return nil
		}
	}
	if s.files >= maxSearchFiles || s.bytes >= maxSearchBytes {
		s.stopped = true
		s.notes = append(s.notes, fmt.Sprintf("[stopped after scanning %d files and %d bytes; results may be incomplete]", s.files, s.bytes))
		return filepath.SkipAll
	}
	s.files++
	s.bytes += info.Size()
	if info.Size() > maxSearchFileBytes {
		return nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	if len(data) > maxSearchFileBytes {
		return nil // file grew between Stat and ReadFile
	}
	sniff := data
	if len(sniff) > searchBinarySniff {
		sniff = sniff[:searchBinarySniff]
	}
	if bytes.IndexByte(sniff, 0) >= 0 {
		return nil
	}
	rel, err := filepath.Rel(s.root, p)
	if err != nil {
		return nil
	}
	rel = filepath.ToSlash(rel)
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if !s.re.MatchString(line) {
			continue
		}
		s.hits = append(s.hits, fmt.Sprintf("%s:%d: %s", rel, i+1, searchLine(line)))
		if len(s.hits) > s.max {
			s.truncated = true
			return filepath.SkipAll
		}
	}
	return nil
}

// result renders the collected matches plus any limit notes.
func (s *searchScan) result() (string, bool) {
	hits := s.hits
	if s.truncated && len(hits) > s.max {
		hits = hits[:s.max]
	}
	notes := make([]string, 0, 2)
	if s.truncated {
		notes = append(notes, fmt.Sprintf("[showing %d of at least %d matches; narrow path/include or raise max_results]", s.max, len(s.hits)))
	}
	notes = append(notes, s.notes...)
	if len(hits) == 0 {
		if len(notes) == 0 {
			return "no matches", true
		}
		return "no matches\n" + strings.Join(notes, "\n"), true
	}
	out := strings.Join(hits, "\n")
	if len(notes) > 0 {
		out += "\n" + strings.Join(notes, "\n")
	}
	return out, true
}

// searchLine trims a line and cuts it to maxSearchLineRunes runes.
func searchLine(line string) string {
	line = strings.TrimSpace(line)
	if utf8.RuneCountInString(line) <= maxSearchLineRunes {
		return line
	}
	return string([]rune(line)[:maxSearchLineRunes])
}
