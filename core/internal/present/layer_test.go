package present

import (
	"go/build"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func allowedImport(path string) bool {
	switch path {
	case "github.com/bivlabs/biv/core/internal/present/plainwords":
		return true
	case "golang.org/x/text/width":
		return true
	case "github.com/bivlabs/biv/core/protocol", "github.com/bivlabs/biv/core/internal/core", "github.com/bivlabs/biv/core/internal/provider":
		return true
	}
	root, _, _ := strings.Cut(path, "/")
	switch root {
	case "os", "net", "io", "syscall", "unsafe", "embed":
		return false
	}
	if strings.Contains(root, ".") {
		return false
	}
	p, err := build.Default.Import(path, "", build.FindOnly)
	return err == nil && p.Goroot
}

func TestLayerImports(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checker, err := filepath.Glob("plainwords/*.go")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, checker...)
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range f.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if !allowedImport(path) {
				t.Errorf("%s imports %q outside the pure presentation layer", file, path)
			}
		}
	}
}

func TestLayerRejectsImports(t *testing.T) {
	for _, path := range []string{"os", "os/exec", "net", "net/http", "io/fs", "syscall",
		"github.com/bivlabs/biv/core/internal/tools", "github.com/bivlabs/biv/core/protocol/subpackage", "example.org/pkg", "notstdlib"} {
		if allowedImport(path) {
			t.Errorf("allowed %q", path)
		}
	}
}
