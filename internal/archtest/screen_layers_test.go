package archtest

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"strings"
	"testing"
)

const publicProtocol = "github.com/bivlabs/biv/core/protocol"

func TestBuilderProtocolReplace(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "go", "mod", "edit", "-json")
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var mod struct {
		Replace []struct {
			Old, New struct{ Path, Version string }
		}
	}
	if err := json.Unmarshal(out, &mod); err != nil {
		t.Fatal(err)
	}
	if len(mod.Replace) != 1 || mod.Replace[0].Old.Path != publicProtocol || mod.Replace[0].Old.Version != "" ||
		mod.Replace[0].New.Path != "./core/protocol" || mod.Replace[0].New.Version != "" {
		t.Errorf("only the in-repository core/protocol replace is allowed; got %v", mod.Replace)
	}
}

func TestBuilderLayerImports(t *testing.T) {
	root := os.DirFS("../..")
	fset := token.NewFileSet()
	err := fs.WalkDir(root, ".", func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch {
			case file == "core", entry.Name() == "testdata", entry.Name() == "vendor",
				file != "." && strings.HasPrefix(entry.Name(), "."), entry.Name() == "node_modules":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(file, ".go") {
			return nil
		}
		src, err := fs.ReadFile(root, file)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(fset, file, src, parser.ImportsOnly)
		if err != nil {
			return err
		}
		dir := path.Dir(file)
		for _, imp := range f.Imports {
			p := importPath(t, imp)
			if inTree(p, "github.com/bivlabs/biv/core") && p != publicProtocol {
				t.Errorf("%s: builder may only import %s from the engine", fset.Position(imp.Pos()), publicProtocol)
			}
			if inTree(dir, "internal/screen/conn") || inTree(dir, "internal/screen/view") || inTree(dir, "internal/screen/folder") {
				if inTree(p, "charm.land") || inTree(p, "github.com/charmbracelet") ||
					strings.HasPrefix(p, "github.com/alecthomas/chroma") || inTree(p, "golang.org/x/term") {
					t.Errorf("%s: %s must not import terminal or styling library %s", fset.Position(imp.Pos()), dir, p)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
