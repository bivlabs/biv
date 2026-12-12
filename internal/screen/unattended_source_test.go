package screen

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestScreenNeverDeclaresUnattended(t *testing.T) {
	const protocolPath = "github.com/bivlabs/biv/core/protocol"
	fset := token.NewFileSet()
	files := 0
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		files++
		names := map[string]bool{}
		for _, spec := range f.Imports {
			if p, _ := strconv.Unquote(spec.Path.Value); p == protocolPath {
				name := "protocol"
				if spec.Name != nil {
					name = spec.Name.Name
				}
				names[name] = true
			}
		}
		for n := range ast.Preorder(f) {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if x, ok := n.X.(*ast.Ident); ok && names[x.Name] && n.Sel.Name == "Unattended" {
					t.Errorf("%s: the screen names %s.Unattended", fset.Position(n.Pos()), x.Name)
				}
			case *ast.BasicLit:
				if v, err := strconv.Unquote(n.Value); n.Kind == token.STRING && err == nil && v == "unattended" {
					t.Errorf("%s: the screen spells the unattended declaration", fset.Position(n.Pos()))
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 50 {
		t.Fatalf("scanned only %d files; the walk is broken", files)
	}
}
