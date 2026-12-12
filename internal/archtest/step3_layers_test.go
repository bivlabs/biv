package archtest

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"iter"
	"strconv"
	"strings"
	"testing"
)

func TestStep3LayerImports(t *testing.T) {
	for _, layer := range []string{"tools/registry", "tools/gate", "agent/...", "decisions", "goals", "sessions", "runstate"} {
		t.Run(layer, func(t *testing.T) {
			layerFiles(t, layer, parser.ImportsOnly, func(fset *token.FileSet, f *ast.File) {
				for _, imp := range f.Imports {
					path := importPath(t, imp)
					var forbidden bool
					switch layer {
					case "tools/registry":
						if path == engineInternal+"provider" || path == "github.com/bivlabs/biv/core/protocol" {
							continue
						}
						p, err := build.Default.Import(path, "", build.FindOnly)
						forbidden = err != nil || !p.Goroot
					case "tools/gate":
						forbidden = path == engineInternal+"core"
					default:
						forbidden = path == engineInternal+"core" || inTree(path, engineInternal+"server") || path == "net/http"
					}
					if forbidden {
						t.Errorf("%s: %s must not import %q", fset.Position(imp.Pos()), layer, path)
					}
				}
			})
		})
	}
}

func TestStep3PresentationImportGuardExists(t *testing.T) {
	const path = "../../core/internal/present/layer_test.go"
	f := parseEngineFile(t, token.NewFileSet(), path)
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "TestLayerImports" {
			return
		}
	}
	t.Errorf("%s: keep TestLayerImports as the presentation import allowlist guard", path)
}

func TestStep3ToolsHaveNoInit(t *testing.T) {
	for _, layer := range []string{"tools/registry", "tools/gate", "agent/runtools", "tools"} {
		layerFiles(t, layer, parser.SkipObjectResolution, func(fset *token.FileSet, f *ast.File) {
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "init" {
					t.Errorf("%s: %s must not register via func init()", fset.Position(fn.Pos()), layer)
				}
			}
		})
	}
}

func parseEngineFile(t *testing.T, fset *token.FileSet, path string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestStep3NoToolNameDispatch(t *testing.T) {
	fset := token.NewFileSet()
	for _, file := range []string{"run_tools.go", "run_executor.go", "execute.go"} {
		f := parseEngineFile(t, fset, "../../core/internal/core/"+file)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			for node := range ast.Preorder(fn) {
				sw, ok := node.(*ast.SwitchStmt)
				if !ok {
					continue
				}
				tag, ok := ast.Unparen(sw.Tag).(*ast.SelectorExpr)
				if !ok || tag.Sel.Name != "Name" {
					continue
				}
				for _, stmt := range sw.Body.List {
					checkDispatchCase(t, fset, fn.Name.Name, stmt.(*ast.CaseClause))
				}
			}
		}
	}
}

func checkDispatchCase(t *testing.T, fset *token.FileSet, fn string, clause *ast.CaseClause) {
	t.Helper()
	normalize := strings.NewReplacer("_", "", "-", "").Replace
	for _, expr := range clause.List {
		lit, ok := ast.Unparen(expr).(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			continue
		}
		name, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatal(err)
		}
		for _, stmt := range clause.Body {
			for method := range calledMethods(stmt) {
				if strings.EqualFold(normalize(name), normalize(method.Sel.Name)) {
					t.Errorf("%s: %s dispatches %q to .%s; bind the handler in the registry",
						fset.Position(method.Pos()), fn, name, method.Sel.Name)
				}
			}
		}
	}
}

func calledMethods(root ast.Node) iter.Seq[*ast.SelectorExpr] {
	return func(yield func(*ast.SelectorExpr) bool) {
		for node := range ast.Preorder(root) {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				continue
			}
			if sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok && !yield(sel) {
				return
			}
		}
	}
}
