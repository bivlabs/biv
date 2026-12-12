package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func instructionTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for path, content := range files {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		switch {
		case strings.HasSuffix(path, "/"):
			err = os.MkdirAll(full, 0o700)
		case strings.HasPrefix(content, "->"):
			err = os.Symlink(strings.ReplaceAll(content[2:], "$ROOT", root), full)
		default:
			err = os.WriteFile(full, []byte(content), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func ruleLines(tag string, n int) string {
	var text strings.Builder
	for i := 1; text.Len() < n; i++ {
		line := fmt.Sprintf("%s rule %04d ", tag, i)
		text.WriteString(line + strings.Repeat("x", 63-len(line)) + "\n")
	}
	return text.String()[:n]
}

type instructionNote struct {
	prefix    string
	has, lack []string
}

func TestInstructionFilesComeFromTheRepositoryRootDownToTheWorkspace(t *testing.T) {
	var mu sync.Mutex
	var system string
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{
			func(_ context.Context, in provider.Input) (provider.Turn, error) {
				mu.Lock()
				system = in.System
				mu.Unlock()
				return provider.Turn{Text: "done"}, nil
			}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	header := func(path, content string) string { return "Workspace instructions from " + path + ":\n" + content }
	file := func(path, status string, size int, reason string, limit int) core.InstructionFile {
		reported := core.InstructionFile{Path: path, Status: status, Limit: limit, Reason: reason}
		if size >= 0 {
			n := int64(size)
			reported.Size = &n
		}
		return reported
	}
	loaded := func(path, content string) core.InstructionFile { return file(path, "loaded", len(content), "", 0) }
	shadowed := func(path, content, usedBy string) core.InstructionFile {
		reported := file(path, "skipped", len(content), "shadowed", 0)
		reported.UsedBy = usedBy
		return reported
	}
	const (
		agents   = "AGENTS rule: keep the change small.\n"
		claude   = "CLAUDE rule: prefer tabs.\n"
		dot      = "DOT-CLAUDE rule: run the checks.\n"
		local    = "LOCAL rule: my own preference.\n"
		imported = "@AGENTS.md\n" + claude
		notes    = "NOTES rule: shared by link.\n"
		imports  = "Follow these rules.\n@docs/rules.md\n```\n@inside-a-fence\n```\n"
	)
	fifty := map[string]string{}
	for _, tag := range []string{"ROOT", "THIRD", "SECOND", "FIRST"} {
		fifty[tag] = ruleLines(tag, 50<<10)
	}
	for i, test := range []struct {
		name, workspace, home string
		files                 map[string]string
		want                  []core.InstructionFile
		instructions          string
		model, once, hidden   []string
		notes                 []instructionNote
	}{
		{name: "CLAUDE.md alone", files: map[string]string{".git/": "", "CLAUDE.md": claude},
			want: []core.InstructionFile{loaded("CLAUDE.md", claude)}, instructions: "CLAUDE.md",
			model: []string{header("CLAUDE.md", claude)}},
		{name: ".claude/CLAUDE.md then CLAUDE.local.md", files: map[string]string{".git/": "", ".claude/CLAUDE.md": dot, "CLAUDE.local.md": local},
			want: []core.InstructionFile{loaded(".claude/CLAUDE.md", dot), loaded("CLAUDE.local.md", local)}, instructions: ".claude/CLAUDE.md",
			model: []string{header(".claude/CLAUDE.md", dot), header("CLAUDE.local.md", local)}},
		{name: "AGENTS.md beside files that differ", files: map[string]string{".git/": "", "AGENTS.md": agents,
			"CLAUDE.md": imported, ".claude/CLAUDE.md": agents, "CLAUDE.local.md": local},
			want: []core.InstructionFile{loaded("AGENTS.md", agents), shadowed("CLAUDE.md", imported, "AGENTS.md"),
				shadowed(".claude/CLAUDE.md", agents, "AGENTS.md"), shadowed("CLAUDE.local.md", local, "AGENTS.md")},
			instructions: "AGENTS.md", model: []string{header("AGENTS.md", agents)}, once: []string{agents}, hidden: []string{claude, local},
			notes: []instructionNote{{prefix: "Note: CLAUDE.md ", has: []string{"AGENTS.md"}}, {prefix: "Note: .claude/CLAUDE.md ", has: []string{"AGENTS.md"}},
				{prefix: "Note: CLAUDE.local.md ", has: []string{"AGENTS.md"}}}},
		{name: "CLAUDE.md beside a different .claude/CLAUDE.md", files: map[string]string{".git/": "", "CLAUDE.md": claude, ".claude/CLAUDE.md": dot},
			want: []core.InstructionFile{loaded("CLAUDE.md", claude), shadowed(".claude/CLAUDE.md", dot, "CLAUDE.md")}, instructions: "CLAUDE.md",
			model: []string{header("CLAUDE.md", claude)}, hidden: []string{dot},
			notes: []instructionNote{{prefix: "Note: .claude/CLAUDE.md ", has: []string{"CLAUDE.md in the same folder"}}}},
		{name: "the same file read once", files: map[string]string{".git/": "", "AGENTS.md": agents, "CLAUDE.md": "->AGENTS.md",
			".claude/CLAUDE.md": "@../AGENTS.md\n", "CLAUDE.local.md": "\n@./AGENTS.md\n\n@AGENTS.md\n"},
			want: []core.InstructionFile{loaded("AGENTS.md", agents)}, instructions: "AGENTS.md",
			model: []string{header("AGENTS.md", agents)}, once: []string{agents, "Workspace instructions from"},
			hidden: []string{"Note: CLAUDE", "Note: .claude", "imports @"}},
		{name: "a workspace two folders below the repository root", workspace: "a/b", files: map[string]string{".git/": "",
			"AGENTS.md": "ROOT rule\n", "a/AGENTS.md": "MIDDLE rule\n", "a/CLAUDE.md": "MIDDLE-CLAUDE rule\n", "a/b/AGENTS.md": "WORKSPACE rule\n"},
			want: []core.InstructionFile{loaded("../../AGENTS.md", "ROOT rule\n"), loaded("../AGENTS.md", "MIDDLE rule\n"),
				shadowed("../CLAUDE.md", "MIDDLE-CLAUDE rule\n", "../AGENTS.md"), loaded("AGENTS.md", "WORKSPACE rule\n")}, instructions: "../../AGENTS.md", hidden: []string{"MIDDLE-CLAUDE rule"},
			model: []string{header("../../AGENTS.md", "ROOT rule\n"), header("../AGENTS.md", "MIDDLE rule\n"), header("AGENTS.md", "WORKSPACE rule\n")}},
		{name: "files over the 128 KiB total", workspace: "a/b/c", files: map[string]string{".git/": "", "AGENTS.md": fifty["ROOT"],
			"a/AGENTS.md": fifty["THIRD"], "a/b/AGENTS.md": fifty["SECOND"], "a/b/c/AGENTS.md": fifty["FIRST"]},
			want: []core.InstructionFile{file("../../../AGENTS.md", "skipped", 50<<10, "total_limit", 0),
				file("../../AGENTS.md", "partial", 50<<10, "total_limit", 28672), loaded("../AGENTS.md", fifty["SECOND"]),
				loaded("AGENTS.md", fifty["FIRST"])}, instructions: "../../AGENTS.md",
			model: []string{header("../../AGENTS.md", fifty["THIRD"][:28672]) + "\nNote: ../../AGENTS.md is 51200 bytes",
				header("../AGENTS.md", fifty["SECOND"]), header("AGENTS.md", fifty["FIRST"])},
			hidden: []string{"ROOT rule", "THIRD rule 0449"},
			notes: []instructionNote{{prefix: "Note: ../../../AGENTS.md (51200 bytes)", has: []string{"128 KiB", "outside the workspace"}, lack: []string{"read_file"}},
				{prefix: "Note: ../../AGENTS.md is 51200 bytes", has: []string{"28672", "128 KiB", "1-448", "22528", "outside the workspace"}, lack: []string{"read_file"}}}},
		{name: "nothing above the repository root or from the home's .claude", workspace: "repo/sub", home: "repo",
			files: map[string]string{"AGENTS.md": "ABOVE rule\n", "repo/.git/": "", "repo/.claude/CLAUDE.md": "GLOBAL rule\n", "repo/sub/AGENTS.md": "SUB rule\n"},
			want:  []core.InstructionFile{loaded("AGENTS.md", "SUB rule\n")}, instructions: "AGENTS.md",
			model: []string{header("AGENTS.md", "SUB rule\n")}, hidden: []string{"ABOVE rule", "GLOBAL rule", ".claude/CLAUDE.md"}},
		{name: "a workspace that is the home folder", home: ".", files: map[string]string{".claude/CLAUDE.md": "GLOBAL rule\n", "CLAUDE.md": "HOME rule\n"},
			want: []core.InstructionFile{loaded("CLAUDE.md", "HOME rule\n")}, instructions: "CLAUDE.md",
			model: []string{header("CLAUDE.md", "HOME rule\n")}, hidden: []string{"GLOBAL rule", ".claude/CLAUDE.md"}},
		{name: "links", workspace: "repo/a/b", files: map[string]string{"outside.md": "OUTSIDE rule\n", "repo/.git/": "",
			"repo/AGENTS.md": "->$ROOT/outside.md", "repo/notes/rules.md": notes, "repo/a/AGENTS.md": "->../notes/rules.md",
			"repo/a/b/AGENTS.md": "->../../notes/rules.md"},
			want: []core.InstructionFile{file("../../AGENTS.md", "skipped", -1, "outside_link", 0), loaded("../AGENTS.md", notes),
				file("AGENTS.md", "skipped", -1, "outside_link", 0)}, instructions: "../AGENTS.md",
			model: []string{header("../AGENTS.md", notes)}, once: []string{notes}, hidden: []string{"OUTSIDE rule"},
			notes: []instructionNote{{prefix: "Note: ../../AGENTS.md was not read", has: []string{"outside the repository"}},
				{prefix: "Note: AGENTS.md was not read", has: []string{"outside the workspace"}}}},
		{name: "an import line", files: map[string]string{".git/": "", "AGENTS.md": imports},
			want: []core.InstructionFile{loaded("AGENTS.md", imports)}, instructions: "AGENTS.md",
			model: []string{header("AGENTS.md", imports)},
			notes: []instructionNote{{prefix: "Note: AGENTS.md imports", has: []string{"@docs/rules.md", "not loaded"}, lack: []string{"@inside-a-fence"}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := instructionTree(t, test.files)
			if test.home != "" {
				t.Setenv("HOME", filepath.Join(root, test.home))
			}
			input := request(t)
			input.RequestID = fmt.Sprintf("bundle-%d", i)
			input.Workspace = filepath.Join(root, test.workspace)
			inspection, err := engine.InspectWorkspace(t.Context(), input.Workspace)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(inspection.InstructionFiles, test.want) || inspection.Instructions != test.instructions ||
				inspection.InstructionsProblem != "" {
				encoded, _ := json.Marshal(inspection.InstructionFiles)
				t.Fatalf("inspection reported %q %s", inspection.Instructions, encoded)
			}
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("the instruction files stopped the run: %s %s", final.State, final.Error)
			}
			mu.Lock()
			seen := system
			mu.Unlock()
			at := 0
			for _, want := range test.model {
				found := strings.Index(seen[at:], want)
				if found < 0 {
					t.Fatalf("the model input lacks, in order, %.160q", want)
				}
				at += found + len(want)
			}
			for _, once := range test.once {
				if n := strings.Count(seen, once); n != 1 {
					t.Errorf("the model input holds %.60q %d times", once, n)
				}
			}
			for _, hidden := range test.hidden {
				if strings.Contains(seen, hidden) {
					t.Errorf("the model input holds %.80q", hidden)
				}
			}
			for _, note := range test.notes {
				line := ""
				for _, candidate := range strings.Split(seen, "\n") {
					if strings.HasPrefix(candidate, note.prefix) {
						line = candidate
					}
				}
				for _, has := range note.has {
					if !strings.Contains(line, has) {
						t.Errorf("the notice %q lacks %q: %q", note.prefix, has, line)
					}
				}
				for _, lack := range note.lack {
					if line == "" || strings.Contains(line, lack) {
						t.Errorf("the notice %q holds %q: %q", note.prefix, lack, line)
					}
				}
			}
		})
	}
}
