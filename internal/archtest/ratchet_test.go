package archtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	maxFileLines       = 600
	maxTypeMethods     = 60
	maxPackageGoFiles  = 60
	ratchetFile        = "ratchet.json"
	updateRatchetsFlag = "ARCHTEST_UPDATE"
)

type ratchets struct {
	Files    map[string]int `json:"files"`
	Methods  map[string]int `json:"methods"`
	Packages map[string]int `json:"packages"`
}

func TestRepositoryShapeOnlyImproves(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	got, err := measure(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) == 0 || len(got.Packages) == 0 {
		t.Fatal("measured nothing; the repository scan is broken")
	}
	current := ratchets{
		Files:    overLimit(got.Files, maxFileLines),
		Methods:  overLimit(got.Methods, maxTypeMethods),
		Packages: overLimit(got.Packages, maxPackageGoFiles),
	}
	if os.Getenv(updateRatchetsFlag) != "" {
		if err := lowerRatchets(current); err != nil {
			t.Fatal(err)
		}
	}
	want, err := readRatchets()
	if err != nil {
		t.Fatal(err)
	}
	check(t, "file", "lines", maxFileLines, current.Files, want.Files,
		"split it into smaller files by concern")
	check(t, "type", "methods", maxTypeMethods, current.Methods, want.Methods,
		"move the behavior into a smaller type that owns its own state")
	check(t, "package", "Go files", maxPackageGoFiles, current.Packages, want.Packages,
		"move a feature into its own package")
}

func check(t *testing.T, kind, unit string, limit int, current, ceilings map[string]int, remedy string) {
	t.Helper()
	for _, name := range slices.Sorted(maps.Keys(current)) {
		n := current[name]
		ceiling, listed := ceilings[name]
		switch {
		case !listed:
			t.Errorf("%s %s has %d %s, over the limit of %d: %s; do not add it to %s",
				kind, name, n, unit, limit, remedy, ratchetFile)
		case n > ceiling:
			t.Errorf("%s %s grew to %d %s, past its ceiling of %d in %s: %s instead of raising the ceiling",
				kind, name, n, unit, ceiling, ratchetFile, remedy)
		case n < ceiling:
			t.Errorf("%s %s shrank to %d %s; lower its ceiling in %s to %d (or run the test with %s=1)",
				kind, name, n, unit, ratchetFile, n, updateRatchetsFlag)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(ceilings)) {
		if _, still := current[name]; !still {
			t.Errorf("%s %s is now within the limit of %d %s or gone; remove it from %s (or run the test with %s=1)",
				kind, name, limit, unit, ratchetFile, updateRatchetsFlag)
		}
	}
}

func overLimit(sizes map[string]int, limit int) map[string]int {
	over := map[string]int{}
	for name, n := range sizes {
		if n > limit {
			over[name] = n
		}
	}
	return over
}

func lowerRatchets(current ratchets) error {
	old, err := readRatchets()
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	first := err != nil
	lower := func(cur, ceilings map[string]int) map[string]int {
		out := map[string]int{}
		for name, n := range cur {
			ceiling, listed := ceilings[name]
			switch {
			case first:
				out[name] = n
			case listed:
				out[name] = min(n, ceiling)
			}
		}
		return out
	}
	next := ratchets{
		Files:    lower(current.Files, old.Files),
		Methods:  lower(current.Methods, old.Methods),
		Packages: lower(current.Packages, old.Packages),
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(ratchetFile, append(data, '\n'), 0o644)
}

func readRatchets() (ratchets, error) {
	var r ratchets
	data, err := os.ReadFile(ratchetFile)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("%s: %w", ratchetFile, err)
	}
	return r, nil
}

type sizes struct {
	Files, Methods, Packages map[string]int
}

func measure(root string) (sizes, error) {
	s := sizes{Files: map[string]int{}, Methods: map[string]int{}, Packages: map[string]int{}}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "testdata", "bin", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s.Files[rel] = bytes.Count(src, []byte("\n"))
		if strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		dir := path.Dir(rel)
		s.Packages[dir]++
		file, err := parser.ParseFile(fset, p, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv != nil && len(fn.Recv.List) == 1 {
				if name := receiverName(fn.Recv.List[0].Type); name != "" {
					s.Methods[dir+"."+name]++
				}
			}
		}
		return nil
	})
	return s, err
}

func receiverName(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.StarExpr:
		return receiverName(e.X)
	case *ast.IndexExpr:
		return receiverName(e.X)
	case *ast.IndexListExpr:
		return receiverName(e.X)
	case *ast.Ident:
		return e.Name
	}
	return ""
}
