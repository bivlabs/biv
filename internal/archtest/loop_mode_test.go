package archtest

import (
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const modeReaders = `core/browser_dev.go core/cache_affinity.go core/goal_acceptance.go core/goal_activity.go
core/goal_checks.go core/goal_progress.go core/goal_reflection.go core/goal_types.go core/hosted_images.go
core/instruction_files.go core/lsp_edits.go core/memory.go core/memory_decide.go core/memory_eligibility.go
core/memory_forget.go core/previous_run.go core/request_parse.go core/run_tools.go core/task_admission.go
core/task_admission_failure.go core/work_disposition_types.go service/export.go`

func TestRequestModeReaders(t *testing.T) {
	allowed := strings.Fields(modeReaders)
	seen := map[string]bool{}
	listed, fset, config := enginePackageTypes(t)
	corePath := engineInternal + "core"
	for path, p := range listed {
		if path != corePath && !slices.Contains(p.Deps, corePath) {
			continue
		}
		var files []*ast.File
		writes := map[ast.Expr]bool{}
		for _, name := range p.GoFiles {
			f := parseEngineFile(t, fset, filepath.Join(p.Dir, name))
			files = append(files, f)
			ast.Inspect(f, func(n ast.Node) bool {
				if a, ok := n.(*ast.AssignStmt); ok && a.Tok == token.ASSIGN {
					for _, lhs := range a.Lhs {
						writes[lhs] = true
					}
				}
				return true
			})
		}
		info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
		if _, err := config.Check(path, fset, files, info); err != nil {
			t.Fatal(err)
		}
		for expr, sel := range info.Selections {
			if expr.Sel.Name != "Mode" || writes[expr] {
				continue
			}
			owner := sel.Obj().Pkg()
			if owner == nil || owner.Path() != corePath {
				continue
			}
			field, _, _ := types.LookupFieldOrMethod(owner.Scope().Lookup("Request").Type(), false, owner, "Mode")
			if field != sel.Obj() {
				continue
			}
			name := strings.TrimPrefix(path, engineInternal) + "/" + filepath.Base(fset.Position(expr.Pos()).Filename)
			seen[name] = true
			if !slices.Contains(allowed, name) {
				t.Errorf("%s: new Request.Mode reader %s", fset.Position(expr.Pos()), name)
			}
		}
	}
	for _, name := range allowed {
		if !seen[name] {
			t.Errorf("remove obsolete mode reader %s", name)
		}
	}
}
