package archtest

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

const engineInternal = "github.com/bivlabs/biv/core/internal/"

func TestEngineTransportLayers(t *testing.T) {
	const server = engineInternal + "server"
	for _, layer := range []string{"service", "server/rpc"} {
		t.Run(layer, func(t *testing.T) {
			layerFiles(t, layer+"/...", parser.ImportsOnly, func(fset *token.FileSet, f *ast.File) {
				for _, imp := range f.Imports {
					path := importPath(t, imp)
					if inTree(path, "net/http") || layer == "service" && inTree(path, server) {
						t.Errorf("%s imports %s across the %s layer", fset.Position(imp.Pos()), path, layer)
					}
				}
			})
		})
	}
}

func inTree(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+"/")
}

func importPath(t *testing.T, imp *ast.ImportSpec) string {
	t.Helper()
	path, err := strconv.Unquote(imp.Path.Value)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func layerFiles(t *testing.T, pattern string, mode parser.Mode, visit func(*token.FileSet, *ast.File)) {
	t.Helper()
	layer, recursive := strings.CutSuffix(pattern, "/...")
	root := filepath.Join("../../core/internal", layer)
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && file != root && !recursive {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, file, nil, mode)
		if err != nil {
			return err
		}
		visit(fset, f)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
