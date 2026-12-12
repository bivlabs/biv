package archtest

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestStep3RunBinding(t *testing.T) {
	listed, fset, config := enginePackageTypes(t)
	for _, layer := range []string{"tools", "core"} {
		p := listed[engineInternal+layer]
		if len(p.GoFiles) == 0 {
			t.Fatalf("no production files listed for %s", layer)
		}
		var files []*ast.File
		for _, name := range p.GoFiles {
			files = append(files, parseEngineFile(t, fset, filepath.Join(p.Dir, name)))
		}
		info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
		pkg, err := config.Check(p.ImportPath, fset, files, info)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(layer+"/globals", func(t *testing.T) {
			for _, name := range pkg.Scope().Names() {
				v, ok := pkg.Scope().Lookup(name).(*types.Var)
				if !ok {
					continue
				}
				typ := namedType(v.Type())
				if typ != nil && typ.Pkg() != nil && typ.Pkg().Path() == engineInternal+"tools/registry" &&
					(typ.Name() == "Registry" || typ.Name() == "Snapshot") {
					t.Errorf("%s: package variable %s holds registry.%s; keep it on the engine or run",
						fset.Position(v.Pos()), name, typ.Name())
				}
			}
		})
		if layer != "core" {
			continue
		}
		for _, edge := range []struct {
			file, receiver, method, targetPkg, targetType, targetMethod string
		}{
			{"execute.go", "Engine", "loop", "core", "boundRunTools", "invoke"},
			{"goal_checks.go", "Engine", "runChecks", "core", "boundRunTools", "invoke"},
			{"run_tools.go", "boundRunTools", "invoke", "tools/gate", "Gate", "Invoke"},
		} {
			t.Run(edge.method, func(t *testing.T) {
				for _, file := range files {
					if filepath.Base(fset.Position(file.Pos()).Filename) != edge.file {
						continue
					}
					for _, d := range file.Decls {
						fn, ok := d.(*ast.FuncDecl)
						if !ok || fn.Recv == nil || fn.Name.Name != edge.method || receiverName(fn.Recv.List[0].Type) != edge.receiver {
							continue
						}
						for sel := range calledMethods(fn.Body) {
							if sel.Sel.Name != edge.targetMethod {
								continue
							}
							if s := info.Selections[sel]; s != nil {
								recv := namedType(s.Recv())
								if recv != nil && recv.Pkg() != nil && recv.Pkg().Path() == engineInternal+edge.targetPkg && recv.Name() == edge.targetType {
									return
								}
							}
						}
					}
				}
				t.Errorf("%s: %s.%s must call %s.%s", edge.file, edge.receiver, edge.method, edge.targetType, edge.targetMethod)
			})
		}
	}
}

type listedPackage struct {
	ImportPath, Dir, Export string
	GoFiles, Deps           []string
}

func enginePackageTypes(t *testing.T) (map[string]listedPackage, *token.FileSet, types.Config) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "list", "-mod=readonly", "-deps", "-export",
		"-json=ImportPath,Dir,Export,GoFiles,Deps", "./...")
	cmd.Dir = "../../core"
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if err != nil {
		t.Fatalf("list engine package types: %v\n%s", err, stderr.Bytes())
	}
	listed := map[string]listedPackage{}
	dec := json.NewDecoder(bytes.NewReader(data))
	for dec.More() {
		var p listedPackage
		if err := dec.Decode(&p); err != nil {
			t.Fatal(err)
		}
		listed[p.ImportPath] = p
	}
	fset := token.NewFileSet()
	config := types.Config{Importer: importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(listed[path].Export)
	})}
	return listed, fset, config
}

func namedType(typ types.Type) *types.TypeName {
	typ = types.Unalias(typ)
	if ptr, ok := typ.(*types.Pointer); ok {
		typ = types.Unalias(ptr.Elem())
	}
	if n, ok := typ.(*types.Named); ok {
		return n.Obj()
	}
	return nil
}
