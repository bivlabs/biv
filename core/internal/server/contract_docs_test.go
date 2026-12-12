package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestDocsNameEveryRouteAndFeature(t *testing.T) {
	routes, features := registeredRoutesAndFeatures(t)
	if len(routes) < 100 || len(features) < 90 {
		t.Fatalf("found %d routes and %d features; the source scan is broken", len(routes), len(features))
	}
	text := englishDocs(t)
	documented := map[string]bool{}
	for _, p := range docPath.FindAllString(text, -1) {
		documented[normalizedPath(p)] = true
	}
	for _, route := range routes {
		_, path, _ := strings.Cut(route, " ")
		if !documented[normalizedPath(path)] {
			t.Errorf("route %q is in no English doc; add it to docs/core-contract.md", route)
		}
	}
	for name, value := range features {
		if !strings.Contains(text, value) {
			t.Errorf("feature %s (%q) is in no English doc; name it where docs/core-contract.md describes it", name, value)
		}
	}
}

var (
	docPath    = regexp.MustCompile(`/v1/[A-Za-z0-9_./{}-]*`)
	pathParam  = regexp.MustCompile(`\{[^}]*\}`)
	routeShape = regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE) /v1/`)
)

func normalizedPath(p string) string {
	return strings.TrimRight(pathParam.ReplaceAllString(p, "{}"), "./")
}

func registeredRoutesAndFeatures(t *testing.T) ([]string, map[string]string) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var routes []string
	features := map[string]string{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "HandleFunc" || len(n.Args) == 0 {
					return true
				}
				if pattern, ok := stringLiteral(n.Args[0]); ok && routeShape.MatchString(pattern) {
					routes = append(routes, pattern)
				}
			case *ast.ValueSpec:
				for i, ident := range n.Names {
					if !strings.HasSuffix(ident.Name, "Feature") || i >= len(n.Values) {
						continue
					}
					if value, ok := stringLiteral(n.Values[i]); ok {
						features[ident.Name] = value
					}
				}
			}
			return true
		})
	}
	slices.Sort(routes)
	return slices.Compact(routes), features
}

func stringLiteral(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

func englishDocs(t *testing.T) string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("..", "..", "docs", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	paths = append(paths, filepath.Join("..", "..", "README.md"))
	var b strings.Builder
	for _, p := range paths {
		if strings.HasSuffix(p, ".ko.md") {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	return b.String()
}
