package core

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/gate"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

func TestPicturesLocalOnlyThePersonTurnsItOff(t *testing.T) {
	loop := Request{Loop: LoopRequest{Version: 1}}
	with := func(edit func(*Request)) Request {
		q := loop
		edit(&q)
		return q
	}
	errDenied := errors.New("denied")
	for _, tc := range []struct {
		name   string
		run    Run
		answer error
		asked  bool
		off    bool
	}{
		{"unattended", Run{Request: with(func(q *Request) { q.Unattended = true })}, nil, false, false},
		{"unattended thread", Run{Request: loop, Attendance: protocol.Unattended}, nil, false, false},
		{"reminder", Run{Request: with(func(q *Request) { q.Reminder = &ReminderOrigin{} })}, nil, false, false},
		{"helper", Run{Request: loop, ParentRunID: "root"}, nil, false, false},
		{"other client", Run{Request: with(func(q *Request) { q.AgentClient = true })}, nil, false, false},
		{"attended, no", Run{Request: loop}, errDenied, true, false},
		{"attended, yes", Run{Request: loop}, nil, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := new(atomic.Bool)
			local.Store(true)
			e := &Engine{config: Config{SetPicturesLocal: func(_ context.Context, on bool) error { local.Store(on); return nil }}}
			snap, err := bindPicturesLocal(runTools{engine: e, run: tc.run}, registry.New[registryInputs, tools.Assessment]().Snapshot())
			if err != nil {
				t.Fatal(err)
			}
			bound, err := snap.Bind(registryInputs{})
			if err != nil {
				t.Fatal(err)
			}
			op, err := bound.Resolve(runtools.PicturesLocalName)
			if err != nil {
				t.Fatal(err)
			}
			asked := false
			g := gate.Gate{Ports: gate.Ports{
				Validate:       bound.Validate,
				WorkspaceGrant: bound.WorkspaceGrant,
				CheckGoal:      func() error { return nil },
				Assess: func(ctx context.Context, call provider.ToolCall) tools.Assessment {
					return op.Assess(ctx, call).Facts
				},
				RecordActions: func([]tools.Action, string, string) error { return nil },
				AwaitApproval: func(_ context.Context, _ provider.ToolCall, d *tools.Danger) error {
					asked = true
					if d == nil || d.Class != tools.PicturesSend {
						t.Errorf("asked with %+v", d)
					}
					return tc.answer
				},
				Run: bound.Execute,
			}}
			q := tc.run.Request
			policy := gate.Policy{Unattended: q.Unattended, AgentClient: q.AgentClient, Child: tc.run.ParentRunID != ""}
			r, err := g.Invoke(t.Context(), policy, provider.ToolCall{ID: "off", Name: runtools.PicturesLocalName, Arguments: json.RawMessage(`{"local":false}`)})
			if asked != tc.asked || local.Load() == tc.off {
				t.Fatalf("asked=%t local=%t output=%q err=%v", asked, local.Load(), r.Output, err)
			}
			var out runtools.PicturesLocalResult
			switch {
			case !tc.asked:
				if err != nil || json.Unmarshal([]byte(r.Output), &out) != nil || out.Refused != runtools.PicturesLocalOnlyPerson {
					t.Fatalf("refusal %q %v", r.Output, err)
				}
			case tc.answer != nil:
				if !errors.Is(err, errDenied) {
					t.Fatalf("no answer: %v", err)
				}
			case err != nil || json.Unmarshal([]byte(r.Output), &out) != nil || !out.Saved || out.Local:
				t.Fatalf("yes: %q %v", r.Output, err)
			}
		})
	}
}

func TestPicturesLocalImageDataFilledOnlyAtKnownPlaces(t *testing.T) {
	want := []string{
		"core/context_compact_native.go:compactAt",
		"core/execute.go:loop",
		"core/generation.go:generate",
		"core/handoff_summary.go:summarizeHandoff",
		"core/images.go:picturesLocalInput",
	}
	var got []string
	root := ".."
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				fills := false
				switch n := n.(type) {
				case *ast.AssignStmt:
					fills = slices.ContainsFunc(n.Lhs, func(x ast.Expr) bool {
						sel, ok := x.(*ast.SelectorExpr)
						return ok && sel.Sel.Name == "ImageData"
					})
				case *ast.KeyValueExpr:
					key, ok := n.Key.(*ast.Ident)
					fills = ok && key.Name == "ImageData"
				}
				if fills {
					got = append(got, filepath.ToSlash(rel)+":"+fn.Name.Name)
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	got = slices.Compact(got)
	if !slices.Equal(got, want) {
		t.Fatalf("ImageData is filled at %v, want only %v", got, want)
	}
}

func TestPicturesLocalEverySendWithholdsPictures(t *testing.T) {
	want := map[string]string{
		"core/context_budget.go:countContext:CountTokens":   "withheld",
		"core/context_compact_native.go:compactAt:Compact":  "withheld",
		"core/generation.go:generate:Complete":              "withheld",
		"core/generation.go:prepareReplyWords:Complete":     "own",
		"core/handoff_summary.go:summarizeHandoff:Complete": "own",
	}
	args := map[string]int{"Complete": 3, "Compact": 2, "CountTokens": 2}
	got := map[string]string{}
	root := ".."
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() && rel == "provider" {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		imported := map[string]bool{}
		for _, spec := range file.Imports {
			name := pathpkg.Base(strings.Trim(spec.Path.Value, `"`))
			if spec.Name != nil {
				name = spec.Name.Name
			}
			imported[name] = true
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if n, send := args[sel.Sel.Name]; !send || n != len(call.Args) {
					return true
				}
				if x, ok := sel.X.(*ast.Ident); ok && imported[x.Name] {
					return true
				}
				kind := "sends pictures"
				if sent, ok := call.Args[1].(*ast.Ident); ok {
					switch {
					case picturesWithheldBefore(fn.Body, sent.Name, call.Pos()):
						kind = "withheld"
					case picturesOwnMessages(fn.Body, sent.Name):
						kind = "own"
					}
				}
				got[rel+":"+fn.Name.Name+":"+sel.Sel.Name] = kind
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, want) {
		t.Fatalf("model requests are sent at %v, want %v", got, want)
	}
}

func picturesWithheldBefore(body *ast.BlockStmt, name string, pos token.Pos) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok || assign.Pos() >= pos || len(assign.Rhs) != 1 {
			return true
		}
		call, ok := assign.Rhs[0].(*ast.CallExpr)
		if !ok {
			return true
		}
		fn, ok := call.Fun.(*ast.Ident)
		to, named := assign.Lhs[0].(*ast.Ident)
		found = found || ok && fn.Name == "picturesLocalInput" && named && to.Name == name
		return true
	})
	return found
}

func picturesOwnMessages(body *ast.BlockStmt, name string) bool {
	pictureFree := func(x ast.Expr) bool {
		lit, ok := x.(*ast.CompositeLit)
		free := ok
		ast.Inspect(x, func(n ast.Node) bool {
			if kv, ok := n.(*ast.KeyValueExpr); ok {
				if key, ok := kv.Key.(*ast.Ident); ok && (key.Name == "Images" || key.Name == "ResultImages") {
					free = false
				}
			}
			return true
		})
		return free && lit != nil
	}
	messages, noBytes := false, false
	ast.Inspect(body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok || len(assign.Lhs) != len(assign.Rhs) {
			return true
		}
		for i, lhs := range assign.Lhs {
			rhs := assign.Rhs[i]
			switch lhs := lhs.(type) {
			case *ast.SelectorExpr:
				if x, ok := lhs.X.(*ast.Ident); !ok || x.Name != name {
					continue
				}
				if lhs.Sel.Name == "Messages" {
					messages = pictureFree(rhs)
				}
				if nilled, ok := rhs.(*ast.Ident); lhs.Sel.Name == "ImageData" {
					noBytes = ok && nilled.Name == "nil"
				}
			case *ast.Ident:
				lit, ok := rhs.(*ast.CompositeLit)
				if lhs.Name != name || !ok {
					continue
				}
				noBytes = true
				for _, elt := range lit.Elts {
					var key *ast.Ident
					kv, ok := elt.(*ast.KeyValueExpr)
					if ok {
						key, _ = kv.Key.(*ast.Ident)
					}
					switch {
					case key == nil:
						noBytes = false
					case key.Name == "Messages":
						messages = pictureFree(kv.Value)
					case key.Name == "ImageData":
						noBytes = false
					}
				}
			}
		}
		return true
	})
	return messages && noBytes
}
