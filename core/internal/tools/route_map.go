package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	maxRouteFiles   = 4000
	maxRouteCallers = 20
	maxRouteOutput  = 32 << 10
)

type routeMapArguments struct {
	Path   string `json:"path"`
	Prefix string `json:"prefix"`
}

type routeLink struct {
	At   string `json:"at"`
	Path string `json:"path"`
	Link string `json:"link"`
}

type routeEntry struct {
	Pattern string      `json:"pattern"`
	Handler string      `json:"handler"`
	Callers []routeLink `json:"callers,omitempty"`
}

type routePath struct{ at, path string }

var (
	routeWildcard = regexp.MustCompile(`\{[^}/]*\}|%[sdvq]`)
	routeJoined   = regexp.MustCompile(`\*+`)
)

func routeMap(ctx context.Context, root *os.Root, raw json.RawMessage, skip func(string) bool) (string, error) {
	var args routeMapArguments
	if err := decode(raw, &args); err != nil {
		return "", err
	}
	start := path.Clean(args.Path)
	if !fs.ValidPath(start) {
		return "", fmt.Errorf("%w: path must be inside the workspace", ErrArguments)
	}
	if args.Prefix == "" {
		args.Prefix = "/"
	}
	routes := []routeEntry{}
	var paths []routePath
	fsys, files := root.FS(), 0
	err := fs.WalkDir(fsys, start, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			base := entry.Name()
			if name != start && (strings.HasPrefix(base, ".") || base == "vendor" || base == "testdata" || base == "node_modules" || skip(name)) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		if files++; files > maxRouteFiles {
			return fmt.Errorf("%w: more than %d Go files under %s", ErrArguments, maxRouteFiles, args.Path)
		}
		source, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, name, source, parser.SkipObjectResolution)
		if err != nil {
			return nil
		}
		at := func(node ast.Node) string { return fmt.Sprintf("%s:%d", name, set.Position(node.Pos()).Line) }
		registered := map[*ast.BasicLit]bool{}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "HandleFunc" && selector.Sel.Name != "Handle" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			pattern, err := strconv.Unquote(lit.Value)
			if err != nil || !strings.Contains(pattern, args.Prefix) {
				return true
			}
			registered[lit] = true
			routes = append(routes, routeEntry{Pattern: pattern, Handler: at(call)})
			return true
		})
		add := func(node ast.Node, value string) {
			value, _, _ = strings.Cut(value, "?")
			value, _, _ = strings.Cut(value, "#")
			if strings.HasPrefix(value, args.Prefix) && len(value) <= 512 {
				paths = append(paths, routePath{at(node), routeJoined.ReplaceAllString(value, "*")})
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.BinaryExpr:
				if value, ok := joinedPath(node); ok {
					add(node, value)
					return false
				}
			case *ast.BasicLit:
				if node.Kind == token.STRING && !registered[node] {
					if value, err := strconv.Unquote(node.Value); err == nil {
						add(node, value)
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Slice(routes, func(i, j int) bool { return routes[i].Pattern < routes[j].Pattern })
	for i := range routes {
		route := routes[i].Pattern
		if method, rest, ok := strings.Cut(route, " "); ok && !strings.HasPrefix(method, "/") {
			route = strings.TrimSpace(rest)
		}
		shape := routeWildcard.ReplaceAllString(route, "*")
		for _, named := range paths {
			link := ""
			switch {
			case named.path == route:
				link = "extracted"
			case routeWildcard.ReplaceAllString(named.path, "*") == shape:
				link = "inferred"
			}
			if link != "" && len(routes[i].Callers) < maxRouteCallers {
				routes[i].Callers = append(routes[i].Callers, routeLink{At: named.at, Path: named.path, Link: link})
			}
		}
	}
	note := "The map points at code; open the files before relying on a link. A route with no caller may still be called through a path assembled over several statements."
	kept, size := 0, 0
	for _, route := range routes {
		data, err := json.Marshal(route)
		if err != nil {
			return "", err
		}
		if size += len(data) + 1; size > maxRouteOutput-512 {
			break
		}
		kept++
	}
	if kept < len(routes) {
		note = fmt.Sprintf("Showing %d of %d routes; pass a narrower prefix for the rest. %s", kept, len(routes), note)
	}
	data, err := json.Marshal(struct {
		Routes []routeEntry `json:"routes"`
		Total  int          `json:"routes_total"`
		Note   string       `json:"note"`
	}{routes[:kept], len(routes), note})
	return string(data), err
}

func joinedPath(expr *ast.BinaryExpr) (string, bool) {
	if expr.Op != token.ADD {
		return "", false
	}
	var parts []ast.Expr
	var flatten func(ast.Expr)
	flatten = func(e ast.Expr) {
		switch e := e.(type) {
		case *ast.ParenExpr:
			flatten(e.X)
		case *ast.BinaryExpr:
			if e.Op == token.ADD {
				flatten(e.X)
				flatten(e.Y)
				return
			}
			parts = append(parts, e)
		default:
			parts = append(parts, e)
		}
	}
	flatten(expr)
	value, started := "", false
	for _, part := range parts {
		lit, ok := part.(*ast.BasicLit)
		text := ""
		if ok && lit.Kind == token.STRING {
			unquoted, err := strconv.Unquote(lit.Value)
			if err != nil {
				return "", false
			}
			text = unquoted
		}
		if !started {
			if !strings.HasPrefix(text, "/") {
				continue
			}
			started = true
		}
		if ok && lit.Kind == token.STRING {
			value += text
		} else {
			value += "*"
		}
	}
	return value, started
}
