package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const MaxWriteScopePaths = 32

func NormalizeWriteScope(scope []string) ([]string, error) {
	if len(scope) == 0 || len(scope) > MaxWriteScopePaths {
		return nil, fmt.Errorf("%w: a write scope names 1 to %d paths", ErrArguments, MaxWriteScopePaths)
	}
	cleaned := make([]string, 0, len(scope))
	for _, name := range scope {
		if strings.TrimSpace(name) == "" || len(name) > 4096 || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
			return nil, fmt.Errorf("%w: a write scope path is non-empty UTF-8 text of at most 4096 bytes", ErrArguments)
		}
		slashed := filepath.ToSlash(name)
		clean := path.Clean(slashed)
		if path.IsAbs(slashed) || filepath.IsAbs(name) || clean == ".." || strings.HasPrefix(clean, "../") {
			return nil, fmt.Errorf("%w: write scope path %q is not inside the workspace", ErrArguments, name)
		}
		cleaned = append(cleaned, clean)
	}
	slices.Sort(cleaned)
	cleaned = slices.Compact(cleaned)
	normalized := cleaned[:0]
	for _, name := range cleaned {
		if !slices.ContainsFunc(cleaned, func(other string) bool { return other != name && covers(other, name) }) {
			normalized = append(normalized, name)
		}
	}
	return normalized, nil
}

func WriteScopesOverlap(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if covers(x, y) || covers(y, x) {
				return true
			}
		}
	}
	return false
}

func covers(parent, name string) bool {
	parent, name = strings.ToLower(parent), strings.ToLower(name)
	return parent == "." || parent == name || strings.HasPrefix(name, parent+"/")
}

func checkWriteScope(root *os.Root, scope []string, name string) error {
	if scope == nil {
		return nil
	}
	slashed := filepath.ToSlash(name)
	clean := path.Clean(slashed)
	if path.IsAbs(slashed) || slices.Contains(strings.Split(slashed, "/"), "..") ||
		!slices.ContainsFunc(scope, func(parent string) bool { return covers(parent, clean) }) {
		return fmt.Errorf("%w: %q is outside this task's write scope (%s)", ErrPermission, name, strings.Join(scope, ", "))
	}
	for dir := path.Dir(clean); dir != "."; dir = path.Dir(dir) {
		info, err := root.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect write path: %w", err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%w: %q passes through the symbolic link %q, which a write scope does not follow", ErrPermission, name, dir)
		}
	}
	return nil
}
