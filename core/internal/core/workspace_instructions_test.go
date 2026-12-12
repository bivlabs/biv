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

func bigInstructions() string {
	var text strings.Builder
	for i := 1; i <= 1120; i++ {
		line := fmt.Sprintf("%04d 한국어 규칙 ", i)
		if i == 10 {
			line = "```go "
		}
		text.WriteString(line + strings.Repeat("x", 63-len(line)) + "\n")
	}
	return text.String()
}

func TestAGENTSmdNeverStopsARunAndInspectionReportsHowRunsUseIt(t *testing.T) {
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
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "AGENTS.md"), []byte("Outside rules must not load.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	big := bigInstructions()
	size := func(n int64) *int64 { return &n }
	write := func(t *testing.T, path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target func(workspace string) string) func(*testing.T, string) {
		return func(t *testing.T, workspace string) {
			write(t, filepath.Join(workspace, "docs", "RULES.md"), "Link rules.\n")
			if err := os.Symlink(target(workspace), filepath.Join(workspace, "AGENTS.md")); err != nil {
				t.Fatal(err)
			}
		}
	}
	linked := &core.InstructionFile{Path: "AGENTS.md", Status: "loaded", Size: size(12)}
	for i, test := range []struct {
		name         string
		setup        func(t *testing.T, workspace string)
		file         *core.InstructionFile
		want, hidden []string
	}{
		{name: "absent", setup: func(*testing.T, string) {},
			hidden: []string{"Workspace instructions from", "Note: AGENTS.md"}},
		{name: "small", setup: func(t *testing.T, workspace string) {
			write(t, filepath.Join(workspace, "AGENTS.md"), "Use tabs.\n")
		}, file: &core.InstructionFile{Path: "AGENTS.md", Status: "loaded", Size: size(10)},
			want: []string{"\n\nWorkspace instructions from AGENTS.md:\nUse tabs.\n"}},
		{name: "70 KiB", setup: func(t *testing.T, workspace string) {
			write(t, filepath.Join(workspace, "AGENTS.md"), big)
		}, file: &core.InstructionFile{Path: "AGENTS.md", Status: "partial", Size: size(71680), Limit: 65536, Reason: "too_large"},
			want: []string{"\n\nWorkspace instructions from AGENTS.md:\n" + big[:65472] + "```\n\nNote: AGENTS.md ",
				"71680", "1-1023", "6208", "read_file", "line 1024", "offset_bytes 65472"},
			hidden: []string{"1024 한국어"}},
		{name: "internal link", setup: link(func(string) string { return filepath.Join("docs", "RULES.md") }),
			file: linked, want: []string{"\n\nWorkspace instructions from AGENTS.md:\nLink rules.\n"}},
		{name: "absolute internal link", setup: link(func(workspace string) string {
			return filepath.Join(workspace, "docs", "RULES.md")
		}), file: linked, want: []string{"\n\nWorkspace instructions from AGENTS.md:\nLink rules.\n"}},
		{name: "outside link", setup: func(t *testing.T, workspace string) {
			if err := os.Symlink(filepath.Join(outside, "AGENTS.md"), filepath.Join(workspace, "AGENTS.md")); err != nil {
				t.Fatal(err)
			}
		}, file: &core.InstructionFile{Path: "AGENTS.md", Status: "skipped", Reason: "outside_link"},
			want: []string{"AGENTS.md was not read", "outside the workspace"}, hidden: []string{"Outside rules"}},
		{name: "directory", setup: func(t *testing.T, workspace string) {
			if err := os.Mkdir(filepath.Join(workspace, "AGENTS.md"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, file: &core.InstructionFile{Path: "AGENTS.md", Status: "skipped", Reason: "not_regular"},
			want: []string{"AGENTS.md was not read", "not a regular file"}},
		{name: "unreadable", setup: func(t *testing.T, workspace string) {
			path := filepath.Join(workspace, "AGENTS.md")
			write(t, path, "Secret rules.\n")
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
		}, file: &core.InstructionFile{Path: "AGENTS.md", Status: "skipped", Size: size(14), Reason: "unreadable"},
			want: []string{"AGENTS.md was not read", "could not be read"}, hidden: []string{"Secret rules"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.name == "unreadable" && os.Geteuid() == 0 {
				t.Skip("root reads a file without read permission")
			}
			input := request(t)
			input.RequestID = fmt.Sprintf("agents-%d", i)
			test.setup(t, input.Workspace)
			inspection, err := engine.InspectWorkspace(t.Context(), input.Workspace)
			if err != nil {
				t.Fatal(err)
			}
			var files []core.InstructionFile
			instructions := ""
			if test.file != nil {
				files = []core.InstructionFile{*test.file}
				if test.file.Status != "skipped" {
					instructions = "AGENTS.md"
				}
			}
			if !reflect.DeepEqual(inspection.InstructionFiles, files) || inspection.Instructions != instructions ||
				inspection.InstructionsProblem != "" {
				encoded, _ := json.Marshal(inspection)
				t.Fatalf("inspection reported %s", encoded)
			}
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("AGENTS.md stopped the run: %s %s", final.State, final.Error)
			}
			mu.Lock()
			seen := system
			mu.Unlock()
			for _, want := range test.want {
				if !strings.Contains(seen, want) {
					t.Errorf("the model input lacks %.200q", want)
				}
			}
			for _, hidden := range test.hidden {
				if strings.Contains(seen, hidden) {
					t.Errorf("the model input holds %q", hidden)
				}
			}
		})
	}
}

func TestEarlierWorkspaceObservationsKeepTheirInstructionsProblem(t *testing.T) {
	const problem = "invalid input: AGENTS.md must be a text file below 64 KiB"
	old := `{"kind":"state","workspace_entry":{"workspace":"/w","kind":"existing","entries":1,"files":1,` +
		`"directories":0,"other":0,"complete":true,"limit":1024,"captured_at":"2026-11-24T00:00:00Z",` +
		`"instructions_problem":"` + problem + `"}}`
	decoder := json.NewDecoder(strings.NewReader(old))
	decoder.DisallowUnknownFields()
	var event core.Event
	if err := decoder.Decode(&event); err != nil {
		t.Fatal(err)
	}
	if event.WorkspaceEntry == nil || event.WorkspaceEntry.InstructionsProblem != problem || event.WorkspaceEntry.InstructionFiles != nil {
		t.Fatalf("an earlier observation changed: %+v", event.WorkspaceEntry)
	}
	again, err := json.Marshal(event.WorkspaceEntry)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(again), `"instructions_problem":"`+problem+`"`) {
		t.Fatalf("replay dropped the recorded problem: %s", again)
	}
}
