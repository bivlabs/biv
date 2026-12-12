package execenv

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/core/internal/ext/runtimes"
)

const MaxPathBytes = 32 << 10

var ErrInvalidPath = errors.New("execution_path must be at most 32 KiB without NUL or newline")

func Validate(path *string) error {
	if path != nil && (len(*path) > MaxPathBytes || strings.ContainsAny(*path, "\x00\r\n")) {
		return ErrInvalidPath
	}
	return nil
}

func Clone(path *string) *string {
	if path == nil {
		return nil
	}
	value := *path
	return &value
}

func Equal(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func Snapshot(requested *string) *string {
	if requested != nil {
		return Clone(requested)
	}
	value := os.Getenv("PATH")
	return &value
}

func RunSnapshot(requested *string, dataDir string, system *runtimes.PythonLookup) *string {
	if system == nil {
		system = &runtimes.SystemPython
	}
	return system.OnSearchPath(Snapshot(requested), dataDir)
}

func projectPaths(workspace string) []string {
	return []string{
		filepath.Join(workspace, ".venv", "bin"),
		filepath.Join(workspace, "venv", "bin"),
		filepath.Join(workspace, "node_modules", ".bin"),
	}
}

func SearchPath(workspace, base string) string {
	paths := projectPaths(workspace)
	if base != "" {
		paths = append(paths, base)
	}
	return strings.Join(paths, string(os.PathListSeparator))
}
