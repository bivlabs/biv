package tools

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestFileToolsNeverTouchTheEnginesDataFolder(t *testing.T) {
	for _, git := range []bool{false, true} {
		t.Run(fmt.Sprint("git=", git), func(t *testing.T) {
			home := t.TempDir()
			data := filepath.Join(home, ".biv", "core")
			put := func(name, text string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			route := "package main\n\nimport \"net/http\"\n\nfunc main() { http.HandleFunc(%q, nil) }\n"
			put(filepath.Join(data, "control", "operator.root"), "engine-marker")
			put(filepath.Join(data, "core.log"), "engine-marker\n")
			put(filepath.Join(data, "server.go"), fmt.Sprintf(route, "/v1/engine"))
			put(filepath.Join(home, "notes.txt"), "engine-marker\n")
			put(filepath.Join(home, "app", "server.go"), fmt.Sprintf(route, "/v1/app"))
			if err := os.Symlink(data, filepath.Join(home, "engine")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(".biv", "core"), filepath.Join(home, "near")); err != nil {
				t.Fatal(err)
			}
			if git {
				if out, err := exec.Command("git", "-C", home, "init", "-q").CombinedOutput(); err != nil {
					t.Fatalf("git init: %v %s", err, out)
				}
			}
			e := Executor{Workspace: home, Policy: Policy{Write: true}, Protected: []string{data}}
			call := func(name string, args map[string]any) (string, error) {
				t.Helper()
				arguments, err := json.Marshal(args)
				if err != nil {
					t.Fatal(err)
				}
				return BoundWorkspaceForTest(t, e).Execute(t.Context(), provider.ToolCall{ID: name, Name: name, Arguments: arguments})
			}
			inside := ".biv/core"
			for _, c := range []struct {
				name string
				args map[string]any
			}{
				{"read_file", map[string]any{"path": inside + "/control/operator.root"}},
				{"read_file", map[string]any{"path": "engine/core.log"}},
				{"read_file", map[string]any{"path": "near/core.log"}},
				{"list_files", map[string]any{"path": inside}},
				{"search", map[string]any{"path": "engine", "pattern": "engine-marker"}},
				{"route_map", map[string]any{"path": inside}},
				{"write_file", map[string]any{"path": inside + "/new.txt", "content": "x"}},
				{"edit_file", map[string]any{"path": "engine/core.log", "old": "engine-marker", "new": "x"}},
				{"append_file", map[string]any{"path": inside + "/core.log", "content": "x", "expected_sha256": nil}},
			} {
				if output, err := call(c.name, c.args); !errors.Is(err, ErrProtected) || output != "" {
					t.Errorf("%s %v: %q %v", c.name, c.args, output, err)
				}
			}
			if content, err := os.ReadFile(filepath.Join(data, "core.log")); err != nil || string(content) != "engine-marker\n" {
				t.Fatalf("the data folder changed: %q %v", content, err)
			}
			if _, err := os.Stat(filepath.Join(data, "new.txt")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a file was written in the data folder: %v", err)
			}
			output, err := call("search", map[string]any{"path": ".", "pattern": "engine-marker"})
			if err != nil || !strings.Contains(output, "notes.txt") || strings.Contains(output, "core.log") || strings.Contains(output, "operator.root") {
				t.Fatalf("search reached the data folder: %s %v", output, err)
			}
			output, err = call("route_map", map[string]any{"path": ".", "prefix": "/v1"})
			if err != nil || !strings.Contains(output, "/v1/app") || strings.Contains(output, "/v1/engine") {
				t.Fatalf("route_map reached the data folder: %s %v", output, err)
			}
			output, err = call("route_map", map[string]any{"path": ".biv", "prefix": "/v1"})
			if err != nil || strings.Contains(output, "/v1/engine") {
				t.Fatalf("route_map reached the data folder from .biv: %s %v", output, err)
			}
			for _, link := range []string{"engine/core.log", "near/core.log"} {
				if _, _, err := e.FileVersion(t.Context(), link); !errors.Is(err, ErrProtected) {
					t.Fatalf("FileVersion read the data folder through %s: %v", link, err)
				}
			}
			before := fmt.Sprintf("%x", sha256.Sum256([]byte("engine-marker\n")))
			if _, err := e.ApplyTextChanges(t.Context(), "", []TextChange{{Path: inside + "/core.log", BeforeSHA256: before,
				AfterSHA256: textHash("x"), Text: "x"}}); !errors.Is(err, ErrProtected) {
				t.Fatalf("ApplyTextChanges wrote the data folder: %v", err)
			}
		})
	}
}

func BoundWorkspaceForTest(t *testing.T, e Executor) *registry.Bound[Assessment] {
	t.Helper()
	bound, err := BindWorkspace(e)
	if err != nil {
		t.Fatal(err)
	}
	return bound
}
