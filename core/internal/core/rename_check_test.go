package core_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent"
	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/provider"
)

type renameCheckReply struct {
	State     string            `json:"state"`
	Files     []string          `json:"files"`
	Broken    []lsp.RenameBreak `json:"broken"`
	Unchecked []string          `json:"unchecked"`
}

func renameChecked(t *testing.T, s renameScene, run core.Run) (renameCheckReply, []string, []core.AuditFinding, *looprules.CompletionVerdict) {
	t.Helper()
	content := changeResult(t, s.e, run, "rename", false)
	var reply renameCheckReply
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &reply); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(content), &keys); err != nil {
		t.Fatal(err)
	}
	var breaks []core.AuditFinding
	var verdict *looprules.CompletionVerdict
	for _, ev := range runEvents(t, s.e, run.ID) {
		switch {
		case ev.Kind == "completion_audit" && ev.Audit != nil:
			breaks = nil
			for _, finding := range ev.Audit.Findings {
				if finding.Kind == agent.RenameBroke {
					breaks = append(breaks, finding)
				}
			}
		case ev.Kind == "completion_verdict" && ev.CompletionVerdict != nil:
			verdict = ev.CompletionVerdict
		}
	}
	if verdict == nil {
		t.Fatal("no completion verdict")
	}
	return reply, slices.Sorted(maps.Keys(keys)), breaks, verdict
}

var renameCheckFiles = map[string]string{
	"pkg/decl.go": "package pkg\n\nvar Old = 1\n",
	"pkg/use.go":  "package pkg\n\nvar _ = Old\n",
}

func renameCheckScene(t *testing.T, extra map[string]string) (renameScene, map[string]string) {
	t.Helper()
	files := maps.Clone(renameCheckFiles)
	maps.Copy(files, extra)
	return newRenameScene(t, t.Name(), files, map[string]bool{"go": true}), files
}

var renameCheckRenamed = []string{"pkg/decl.go", "pkg/use.go"}

func TestRenameCheckNamesWhatTheRenameBroke(t *testing.T) {
	renameServe(t)
	s, files := renameCheckScene(t, map[string]string{"pkg/side.go": "package pkg\n\nvar _ = Old // unseen\n"})
	run := s.submit(s.r, renameBrief(), renameCall("Old", "Next", "pkg"))
	reply, _, breaks, verdict := renameChecked(t, s, run)
	want := lsp.RenameBreak{Path: "pkg/side.go", Line: 3, Message: "undefined: Old (fixture)"}
	if reply.State != "renamed" || !slices.Equal(reply.Files, renameCheckRenamed) ||
		!slices.Equal(reply.Broken, []lsp.RenameBreak{want}) || len(reply.Unchecked) != 0 {
		t.Fatalf("reply %+v", reply)
	}
	if len(breaks) != 1 || breaks[0].File != want.Path || breaks[0].Line != want.Line {
		t.Fatalf("audit findings %+v", breaks)
	}
	detail := "pkg/side.go:3: " + want.Message
	if !slices.Contains(verdict.Gaps, looprules.Gap{Code: "audit_finding", Detail: detail}) ||
		!slices.Equal(verdict.RenameBroken, []string{detail}) {
		t.Fatalf("verdict %+v", verdict)
	}
	renamed := maps.Clone(files)
	renamed["pkg/decl.go"], renamed["pkg/use.go"] = "package pkg\n\nvar Next = 1\n", "package pkg\n\nvar _ = Next\n"
	s.expect(t, renamed)
	s.undo(t, run, renameCheckRenamed)
	s.expect(t, files)
}

func TestRenameCheckBreakOutlivesTheFindingCut(t *testing.T) {
	renameServe(t)
	s, _ := renameCheckScene(t, map[string]string{"pkg/side.go": "package pkg\n\nvar _ = Old // unseen\n"})
	var markers strings.Builder
	for i := range 70 {
		fmt.Fprintf(&markers, "TODO step %d\n", i)
	}
	content, err := json.Marshal(map[string]string{"path": "notes.txt", "content": markers.String()})
	if err != nil {
		t.Fatal(err)
	}
	write := provider.ToolCall{ID: "write", Name: "write_file", Arguments: content}
	run := s.submit(s.r, renameBrief(), renameCall("Old", "Next", "pkg"), write)
	_, _, breaks, verdict := renameChecked(t, s, run)
	if len(breaks) != 1 || breaks[0].File != "pkg/side.go" {
		t.Fatalf("rename break after the cut: %+v", breaks)
	}
	if !slices.Equal(verdict.RenameBroken, []string{"pkg/side.go:3: undefined: Old (fixture)"}) {
		t.Fatalf("verdict %+v", verdict)
	}
}

func TestRenameCheckDoesNotBlameWhatWasBrokenBefore(t *testing.T) {
	renameServe(t)
	for _, tc := range []struct {
		name, side string
		unchecked  []string
	}{
		{"broken elsewhere in the folder", "package pkg\n\nvar _ = Gone\n", nil},
		{"an old error on the spot changed", "package pkg\n\nvar _ = Gone + Old // unseen\n", []string{"pkg/side.go:3"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := renameCheckScene(t, map[string]string{"pkg/side.go": tc.side})
			run := s.submit(s.r, renameBrief(), renameCall("Old", "Next", "pkg"))
			reply, _, breaks, verdict := renameChecked(t, s, run)
			if reply.State != "renamed" || len(reply.Broken) != 0 || !slices.Equal(reply.Unchecked, tc.unchecked) ||
				len(breaks) != 0 || len(verdict.RenameBroken) != 0 {
				t.Fatalf("reply %+v findings %+v verdict %+v", reply, breaks, verdict)
			}
		})
	}
}

func TestRenameCheckAddsNothingToACleanRename(t *testing.T) {
	renameServe(t)
	s, _ := renameCheckScene(t, nil)
	run := s.submit(s.r, renameBrief(), renameCall("Old", "Next", "pkg"))
	reply, keys, breaks, verdict := renameChecked(t, s, run)
	if reply.State != "renamed" || !slices.Equal(keys, []string{"files", "files_changed", "state"}) ||
		len(breaks) != 0 || len(verdict.RenameBroken) != 0 ||
		slices.ContainsFunc(verdict.Gaps, func(g looprules.Gap) bool { return g.Code == "audit_finding" }) {
		t.Fatalf("reply %+v keys %v findings %+v verdict %+v", reply, keys, breaks, verdict)
	}
}

func TestRenameCheckThatCannotBeMadeLeavesTheRenameDone(t *testing.T) {
	renameServe(t)
	s, files := renameCheckScene(t, map[string]string{"other/note.go": "package other\n\n// no diagnostics\n"})
	run := s.submit(s.r, renameBrief(), renameCall("Old", "Next", "pkg"))
	reply, _, breaks, verdict := renameChecked(t, s, run)
	if reply.State != "renamed" || !slices.Equal(reply.Files, renameCheckRenamed) || len(reply.Broken) != 0 ||
		!slices.Equal(reply.Unchecked, renameCheckRenamed) || len(breaks) != 0 || len(verdict.RenameBroken) != 0 {
		t.Fatalf("reply %+v findings %+v verdict %+v", reply, breaks, verdict)
	}
	renamed := maps.Clone(files)
	renamed["pkg/decl.go"], renamed["pkg/use.go"] = "package pkg\n\nvar Next = 1\n", "package pkg\n\nvar _ = Next\n"
	s.expect(t, renamed)
	s.undo(t, run, renameCheckRenamed)
	s.expect(t, files)
}
