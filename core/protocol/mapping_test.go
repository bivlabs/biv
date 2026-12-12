package protocol

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestHTTPRouteMapping(t *testing.T) {
	routes := registeredHTTPRoutes(t)
	data, err := os.ReadFile("MAPPING.md")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for i, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, "|") {
			continue
		}
		line = strings.TrimSpace(line)
		cells := strings.Split(strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|"), "|")
		if len(cells) != 4 {
			t.Errorf("MAPPING.md:%d: expected four table cells, got %d", i+1, len(cells))
			continue
		}
		for j := range cells {
			cells[j] = strings.TrimSpace(cells[j])
		}
		if cells[0] == "HTTP route" || cells[0] == "---" {
			continue
		}
		route := strings.Trim(cells[0], "`")
		if first, ok := seen[route]; ok {
			t.Errorf("MAPPING.md:%d: duplicate route %q (first on line %d)", i+1, route, first)
		}
		seen[route] = i + 1
		if !routes[route] {
			t.Errorf("MAPPING.md:%d: route %q is not registered", i+1, route)
		}
		group := Group(cells[1])
		if _, ok := GroupPrefixes[group]; !ok {
			t.Errorf("MAPPING.md:%d: %s: unknown group %q", i+1, route, group)
		}
		if cells[2] == "-" {
			status, reason, _ := strings.Cut(cells[3], ":")
			if (status != "dropped" && status != "later") || strings.TrimSpace(reason) == "" {
				t.Errorf("MAPPING.md:%d: %s: '-' needs a 'dropped: <why>' or 'later: <method>' note", i+1, route)
			}
			continue
		}
		if cells[3] == "" {
			t.Errorf("MAPPING.md:%d: %s: missing migration note", i+1, route)
		}
		for name := range strings.SplitSeq(cells[2], ",") {
			name = strings.TrimSpace(name)
			if spec, ok := Lookup(name); !ok {
				t.Errorf("MAPPING.md:%d: %s: unknown method %q", i+1, route, name)
			} else if spec.Group != group {
				t.Errorf("MAPPING.md:%d: %s: %s belongs to %q, not %q", i+1, route, name, spec.Group, group)
			}
		}
	}
	for route := range routes {
		if seen[route] == 0 {
			t.Errorf("MAPPING.md: missing registered route %q", route)
		}
	}
}

func registeredHTTPRoutes(t *testing.T) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "internal", "server", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	shape := regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE) /v1/`)
	routes := map[string]bool{}
	fset := token.NewFileSet()
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for call := range ast.Preorder(file) {
			c, ok := call.(*ast.CallExpr)
			if !ok || len(c.Args) == 0 {
				continue
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "HandleFunc" {
				continue
			}
			lit, ok := c.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				continue
			}
			if route, err := strconv.Unquote(lit.Value); err == nil && shape.MatchString(route) {
				routes[route] = true
			}
		}
	}
	if len(routes) < 100 {
		t.Fatalf("found only %d registered HTTP routes; the server source scan is broken", len(routes))
	}
	return routes
}
