package agent

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Within resolves name inside root and rejects paths that leave it.
func Within(root, name string) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	root = filepath.Clean(root)

	var candidate string
	switch {
	case name == "" || name == ".":
		candidate = root
	case filepath.IsAbs(name):
		candidate = filepath.Clean(name)
	default:
		candidate = filepath.Clean(filepath.Join(root, name))
	}
	if !inside(root, candidate) {
		return "", fmt.Errorf("path escapes workspace")
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		resolvedRoot = root
	}
	resolved, err := resolveExisting(candidate)
	if err != nil {
		return "", err
	}
	if !inside(resolvedRoot, resolved) {
		return "", fmt.Errorf("path escapes workspace")
	}
	return candidate, nil
}

func resolveExisting(path string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved, nil
	}
	parent := path
	var suffix []string
	for {
		next := filepath.Dir(parent)
		if next == parent {
			return path, nil
		}
		suffix = append([]string{filepath.Base(parent)}, suffix...)
		parent = next
		resolved, err := filepath.EvalSymlinks(parent)
		if err != nil {
			continue
		}
		parts := append([]string{resolved}, suffix...)
		return filepath.Join(parts...), nil
	}
}

// Reserved reports paths the agent uses for its own state.
func Reserved(rel string) bool {
	rel = filepath.ToSlash(rel)
	return rel == ".mika" || strings.HasPrefix(rel, ".mika/")
}

func inside(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	if rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
