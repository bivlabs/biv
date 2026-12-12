package tools

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
)

var ErrProtected = errors.New("protected path")

func (e Executor) protected(name string) bool {
	if len(e.Protected) == 0 {
		return false
	}
	lexical := filepath.Join(e.Workspace, filepath.FromSlash(name))
	real := resolved(lexical)
	return slices.ContainsFunc(e.Protected, func(path string) bool {
		target := resolved(path)
		return within(lexical, path) || within(real, path) || within(lexical, target) || within(real, target)
	})
}

func (e Executor) refuseProtected(name string) error {
	if e.protected(name) {
		return fmt.Errorf("%w: %s holds the engine's own data; file tools never read or write it", ErrProtected, name)
	}
	return nil
}

func resolved(path string) string {
	rest := ""
	for dir := filepath.Clean(path); ; {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}
