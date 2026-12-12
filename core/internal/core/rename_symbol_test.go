package core_test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/turnvcs"
	"github.com/bivlabs/biv/core/internal/vcs"
)

type renameScene struct {
	e      *core.Engine
	r      core.Request
	submit func(core.Request, ...provider.ToolCall) core.Run
}

type renameResult struct {
	State        string   `json:"state"`
	Fallback     *string  `json:"fallback"`
	FilesChanged int      `json:"files_changed"`
	Files        []string `json:"files"`
	Declarations []string `json:"declarations"`
}

type renameEffects struct {
	applied []string
	started int
	asked   int
	ranges  []*core.TurnRange
}

func newRenameScene(t *testing.T, test string, files map[string]string, installed map[string]bool) renameScene {
	t.Helper()
	cfg := core.Config{}
	turnvcs.Bind(&cfg, vcs.New())
	return renameSceneWith(t, cfg, test, files, installed, "-")
}

func renameSceneWith(t *testing.T, cfg core.Config, test string, files map[string]string, installed map[string]bool, documents string) renameScene {
	t.Helper()
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	e, submit := changeThread(t, cfg)
	renameLanguages(e, test, installed, documents)
	r := request(t)
	r.Unattended, r.AllowWrite, r.CodeMap, r.MaxTurns = true, true, true, 4
	r.Loop.Version = 1
	for path, text := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(r.Workspace, path)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.Workspace, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return renameScene{e: e, r: r, submit: submit}
}

func renameBrief() provider.ToolCall {
	return provider.ToolCall{ID: "brief", Name: "set_brief", Arguments: json.RawMessage(
		`{"kind":"change","scale":"small_change","goal":"Rename the name","for_whom":"owner","done_when":["the name is renamed"],"files_estimate":3,"plan_page":"Rename it and check its uses."}`)}
}

func renameCall(name, newName, within string) provider.ToolCall {
	return provider.ToolCall{ID: "rename", Name: "rename_symbol", Arguments: json.RawMessage(
		fmt.Sprintf(`{"name":%q,"new_name":%q,"within":%q}`, name, newName, within))}
}

var renameDiagnostics = provider.ToolCall{ID: "diagnostics", Name: "lsp_query", Arguments: json.RawMessage(`{"method":"diagnostics"}`)}

func (s renameScene) outcome(t *testing.T, run core.Run, wantErr bool) renameResult {
	t.Helper()
	var result renameResult
	if err := json.Unmarshal([]byte(changeResult(t, s.e, run, "rename", wantErr)), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func (s renameScene) effects(t *testing.T, run core.Run) renameEffects {
	t.Helper()
	var got renameEffects
	for _, ev := range runEvents(t, s.e, run.ID) {
		switch {
		case ev.Kind == "file_write_started":
			got.started++
		case ev.Kind == "file_write_finished" && ev.File.Outcome == "applied" && ev.File.ToolCallID == "rename":
			got.applied = append(got.applied, ev.File.Path)
		case ev.Kind == "approval_requested" || ev.Kind == "question_requested":
			got.asked++
		case ev.TurnRange != nil:
			got.ranges = append(got.ranges, ev.TurnRange)
		}
	}
	return got
}

func (s renameScene) expect(t *testing.T, want map[string]string) {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(s.r.Workspace, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == ".git":
			return filepath.SkipDir
		case !d.Type().IsRegular():
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(s.r.Workspace, path)
		got[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, want) {
		t.Fatalf("workspace files:\n got %q\nwant %q", got, want)
	}
}

func (s renameScene) diagnosed(t *testing.T, run core.Run) []string {
	t.Helper()
	var reply core.CodeMapReply
	if err := json.Unmarshal([]byte(changeResult(t, s.e, run, "diagnostics", false)), &reply); err != nil {
		t.Fatal(err)
	}
	return reply.Result.Files
}

func (s renameScene) undo(t *testing.T, target core.Run, want []string) {
	t.Helper()
	s.r.SessionID = target.SessionID
	run := s.submit(s.r, changeBrief("Undo the rename"), undoCall(target.ID))
	if u := undoReceipt(t, s.e, run, target.ID); !slices.Equal(u.Files, want) {
		t.Fatalf("undo restored %v, want %v", u.Files, want)
	}
}

func TestRenameSymbolRenamesTheOneDeclared(t *testing.T) {
	renameServe(t)
	files := map[string]string{
		"pkg/decl.go":    "package pkg\n\nvar Old = 1\n",
		"pkg/use.go":     "package pkg\n\n// Old stays in this comment.\nvar _ = Old + len(\"Old\")\n",
		"other/other.go": "package other\n\nvar Old = 2\n",
	}
	s := newRenameScene(t, "TestRenameSymbolRenamesTheOneDeclared", files, map[string]bool{"go": true})
	run := s.submit(s.r, renameBrief(), renameCall("Old", "Next", "pkg"), renameDiagnostics)
	want := []string{"pkg/decl.go", "pkg/use.go"}
	if got := s.outcome(t, run, false); got.State != "renamed" || got.FilesChanged != 2 || !slices.Equal(got.Files, want) {
		t.Fatalf("rename result: %+v", got)
	}
	s.expect(t, map[string]string{
		"pkg/decl.go":    "package pkg\n\nvar Next = 1\n",
		"pkg/use.go":     "package pkg\n\n// Old stays in this comment.\nvar _ = Next + len(\"Old\")\n",
		"other/other.go": files["other/other.go"],
	})
	if got := s.effects(t, run); !slices.Equal(got.applied, want) || got.started != 2 || got.asked != 0 ||
		len(got.ranges) != 1 || !slices.Equal(got.ranges[0].Files, want) {
		t.Fatalf("one saved change without a question: applied %v, started %d, asked %d, ranges %+v", got.applied, got.started, got.asked, got.ranges)
	}
	if got := s.diagnosed(t, run); !slices.Equal(got, want) {
		t.Fatalf("written files diagnosed: %v", got)
	}
	s.undo(t, run, want)
	s.expect(t, files)
}

func TestRenameSymbolNeedsExactlyOneDeclaration(t *testing.T) {
	renameServe(t)
	files := map[string]string{
		"pkg/decl.go":    "package pkg\n\nvar Old = 1\n",
		"other/other.go": "package other\n\nvar Old = 2\n",
		"tool/run.py":    "def Old():\n    return 1\n\n\ndef helper():\n    return Old()\n\n\nhelper()\n",
	}
	s := newRenameScene(t, "TestRenameSymbolNeedsExactlyOneDeclaration", files, map[string]bool{"go": true, "python": true})
	for _, tc := range []struct {
		name, state  string
		declarations []string
	}{
		{"Old", "ambiguous", []string{"other/other.go:3:5", "pkg/decl.go:3:5", "tool/run.py:1:5"}},
		{"Missing", "not_found", []string{}},
	} {
		run := s.submit(s.r, renameBrief(), renameCall(tc.name, "Next", ""))
		got := s.outcome(t, run, true)
		if got.State != tc.state || got.Fallback != nil || got.FilesChanged != 0 || len(got.Files) != 0 ||
			!slices.Equal(got.Declarations, tc.declarations) {
			t.Fatalf("%s: %+v", tc.name, got)
		}
		if effects := s.effects(t, run); effects.started != 0 || effects.asked != 0 {
			t.Fatalf("%s wrote or asked: %+v", tc.name, effects)
		}
		s.expect(t, files)
	}
	run := s.submit(s.r, renameBrief(), renameCall("helper", "assist", ""))
	if got := s.outcome(t, run, false); got.State != "renamed" || !slices.Equal(got.Files, []string{"tool/run.py"}) {
		t.Fatalf("helper: %+v", got)
	}
	want := maps.Clone(files)
	want["tool/run.py"] = "def Old():\n    return 1\n\n\ndef assist():\n    return Old()\n\n\nassist()\n"
	s.expect(t, want)
}

func TestRenameSymbolRefusesWithoutWriting(t *testing.T) {
	renameServe(t)
	files := map[string]string{
		"pkg/decl.go":      "package pkg\n\nvar Old = 1\n",
		"pkg/.ssh/keys.go": "package pkg\n\nvar _ = Old\n",
	}
	for _, tc := range []struct{ name, newName string }{{"server-refuses", "9bad"}, {"secret-file", "Next"}} {
		t.Run(tc.name, func(t *testing.T) {
			s := newRenameScene(t, "TestRenameSymbolRefusesWithoutWriting", files, map[string]bool{"go": true})
			if tc.name == "secret-file" {
				t.Setenv("HOME", filepath.Join(s.r.Workspace, "pkg"))
			}
			run := s.submit(s.r, renameBrief(), renameCall("Old", tc.newName, ""))
			if got := s.outcome(t, run, true); got.State != "refused" || got.FilesChanged != 0 || len(got.Files) != 0 {
				t.Fatalf("result: %+v", got)
			}
			if effects := s.effects(t, run); effects.started != 0 || effects.asked != 0 {
				t.Fatalf("wrote or asked: %+v", effects)
			}
			s.expect(t, files)
		})
	}
}

func TestRenameSymbolFallsBackToTextWhereNoServerFollows(t *testing.T) {
	renameServe(t)
	files := map[string]string{
		"pkg/decl.go": "package pkg\n\nvar Old = 1\n",
		"web/app.py":  "def helper():\n    return 1\n\n\nhelper()\n",
	}
	s := newRenameScene(t, "TestRenameSymbolFallsBackToTextWhereNoServerFollows", files, map[string]bool{"go": true, "python": false})
	run := s.submit(s.r, renameBrief(), renameCall("helper", "assist", ""))
	if got := s.outcome(t, run, true); got.State != "not_found" || got.Fallback == nil || *got.Fallback != lsp.RenameByText ||
		got.FilesChanged != 0 || len(got.Files) != 0 {
		t.Fatalf("result: %+v", got)
	}
	if effects := s.effects(t, run); effects.started != 0 || effects.asked != 0 {
		t.Fatalf("wrote or asked: %+v", effects)
	}
	s.expect(t, files)
}

func TestRenameSymbolNeedsAChangeBrief(t *testing.T) {
	renameServe(t)
	files := map[string]string{"pkg/decl.go": "package pkg\n\nvar Old = 1\n"}
	s := newRenameScene(t, "TestRenameSymbolNeedsAChangeBrief", files, map[string]bool{"go": true})
	run := s.submit(s.r, renameCall("Old", "Next", ""))
	changeResult(t, s.e, run, "rename", true)
	required := slices.ContainsFunc(runEvents(t, s.e, run.ID), func(ev core.Event) bool { return ev.Kind == "brief_required" })
	if effects := s.effects(t, run); !required || effects.started != 0 || effects.asked != 0 {
		t.Fatalf("brief required %t, effects %+v", required, effects)
	}
	s.expect(t, files)
}

func TestRenameSymbolFailedWriteIsPutBack(t *testing.T) {
	renameServe(t)
	files := map[string]string{
		"pkg/a.go":     "package pkg\n\nvar Old = 1\n",
		"pkg/z/use.go": "package pkg\n\nvar _ = Old\n",
	}
	s := newRenameScene(t, "TestRenameSymbolFailedWriteIsPutBack", files, map[string]bool{"go": true})
	locked := filepath.Join(s.r.Workspace, "pkg", "z")
	if err := os.Chmod(locked, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(locked, 0700); err != nil {
			t.Error(err)
		}
	})
	run := s.submit(s.r, renameBrief(), renameCall("Old", "Next", ""))
	if got := s.outcome(t, run, true); got.State != "refused" || got.FilesChanged != 0 || len(got.Files) != 0 {
		t.Fatalf("rename result: %+v", got)
	}
	got := s.effects(t, run)
	if len(got.applied) == 0 || len(got.applied)%2 != 0 || slices.ContainsFunc(got.applied, func(path string) bool { return path != "pkg/a.go" }) ||
		got.asked != 0 {
		t.Fatalf("writes: applied %v, asked %d", got.applied, got.asked)
	}
	s.expect(t, files)
}
