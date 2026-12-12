package agent

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func renameObserve(a *CompletionEvidence, id, name, arguments, content string) {
	call := provider.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(arguments)}
	a.Observe("tool_started", false, nil, &call)
	a.Observe("message", false, &provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: content}, nil)
}

const renameBrokeReply = `{"state":"renamed","files_changed":1,"files":["a.go"],"broken":[{"path":"b.go","line":3,"message":"undefined: Old (x)"}]}`

func TestRenameBreaksAreFindingsUntilACheckPasses(t *testing.T) {
	a := NewCompletionEvidence()
	renameObserve(a, "r0", "rename_symbol", `{}`, `{"state":"renamed","files_changed":1,"files":["a.go"]}`)
	if got := a.RenameBreaks(); len(got) != 0 {
		t.Fatalf("clean rename: %+v", got)
	}
	renameObserve(a, "r1", "rename_symbol", `{}`, renameBrokeReply)
	want := AuditFinding{Kind: RenameBroke, File: "b.go", Line: 3, Text: "undefined: Old (x)", Reason: "undefined: Old (x)"}
	if got := a.RenameBreaks(); !slices.Equal(got, []AuditFinding{want}) {
		t.Fatalf("findings %+v", got)
	}
	renameObserve(a, "c1", "run_command", `{"argv":["go","build","./..."]}`, `{"exit_code":1}`)
	renameObserve(a, "c2", "run_command", `{"argv":["go","vet","./..."]}`, `{"exit_code":0}`)
	if got := a.RenameBreaks(); len(got) != 1 {
		t.Fatalf("a failed build or a passing lint answered the break: %+v", got)
	}
	renameObserve(a, "c3", "run_command", `{"argv":["go","build","./..."]}`, `{"exit_code":0}`)
	if got := a.RenameBreaks(); len(got) != 0 {
		t.Fatalf("a passing build left %+v", got)
	}
}

func TestRenameBreaksClearOnlyByACheckOfTheirFile(t *testing.T) {
	const broke = `{"state":"renamed","files_changed":1,"files":["pkg/a.go"],"broken":[{"path":"pkg/b.go","line":3,"message":"undefined: Old (x)"}]}`
	diagnostics := func(files, lines string, total int, loading bool) string {
		return fmt.Sprintf(`{"result":{"method":"diagnostics","total":%d,"lines":%s,"files":%s,"loading":%t}}`, total, lines, files, loading)
	}
	shown := `["pkg/b.go:3:9: error: undefined: Old (x)"]`
	for _, tc := range []struct {
		name, tool, arguments, content string
		cleared                        bool
	}{
		{"a test of another package", "run_command", `{"argv":["go","test","./other/..."]}`, `{"exit_code":0}`, false},
		{"a single test file elsewhere", "run_command", `{"argv":["npx","jest","web/a.test.ts"]}`, `{"exit_code":0}`, false},
		{"a build naming nothing", "run_command", `{"argv":["cargo","build"]}`, `{"exit_code":0}`, false},
		{"a build of every package", "run_command", `{"argv":["go","build","./..."]}`, `{"exit_code":0}`, true},
		{"a test of its package tree", "run_command", `{"argv":["sh","-c","go vet ./... && go test ./pkg/..."]}`, `{"exit_code":0}`, true},
		{"a build of its folder", "run_command", `{"argv":["go","build","./pkg"]}`, `{"exit_code":0}`, true},
		{"diagnostics of another file", "lsp_query", `{}`, diagnostics(`["pkg/c.go"]`, `[]`, 0, false), false},
		{"diagnostics still showing it", "lsp_query", `{}`, diagnostics(`["pkg/b.go"]`, shown, 1, false), false},
		{"diagnostics while loading", "lsp_query", `{}`, diagnostics(`["pkg/b.go"]`, `[]`, 0, true), false},
		{"diagnostics cut short", "lsp_query", `{}`, diagnostics(`["pkg/b.go"]`, `["[diagnostics truncated at 0 of 1]"]`, 1, false), false},
		{"diagnostics without it", "lsp_query", `{}`, diagnostics(`["pkg/b.go"]`, `["pkg/b.go:9:1: error: other (x)"]`, 1, false), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := NewCompletionEvidence()
			renameObserve(a, "r", "rename_symbol", `{}`, broke)
			renameObserve(a, "c", tc.tool, tc.arguments, tc.content)
			if got := len(a.RenameBreaks()) == 0; got != tc.cleared {
				t.Fatalf("cleared %t, want %t", got, tc.cleared)
			}
		})
	}
}

func TestFindingLinesNameTheRenameBreaksApart(t *testing.T) {
	lines, broke := FindingLines([]AuditFinding{
		{Kind: "placeholder", File: "a.go", Line: 1, Reason: "adds a marker"},
		{Kind: RenameBroke, File: "b.go", Line: 3, Reason: "undefined: Old"},
		{Kind: "unbacked_claim", Reason: "claims tests pass"},
	})
	if want := []string{"a.go:1: adds a marker", "b.go:3: undefined: Old", "Final answer: claims tests pass"}; !slices.Equal(lines, want) {
		t.Fatalf("lines %q", lines)
	}
	if !slices.Equal(broke, []string{lines[1]}) {
		t.Fatalf("rename lines %q", broke)
	}
}
