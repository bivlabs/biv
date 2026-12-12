package core_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

const (
	studyGuide = "https://docs.example/guide"
	studyOther = "https://docs.example/other"
	studyThird = "https://docs.example/third"
)

func studyGateBrief(t *testing.T, id string, refs ...string) provider.ToolCall {
	b := looprules.Brief{Kind: looprules.Change, Goal: "Build the board", ForWhom: "owner", DoneWhen: []string{"works"},
		FilesEstimate: 1, Scale: looprules.Feature, Unfamiliar: []string{"board"}, Alternatives: alternativesWays("static", looprules.ByBiv)}
	if len(refs) != 0 {
		b.Study = &looprules.Study{Cases: []looprules.StudyCase{{Name: "Board", Takeaway: "Columns", Source: refs[0]}},
			Design: looprules.StudyDesign{Choice: "One page", Why: "Small"}}
		for _, ref := range refs {
			b.Study.References = append(b.Study.References, looprules.StudyReference{Title: "Guide", URL: ref})
		}
	}
	return toolCall(t, id, "set_brief", b)
}

func studyGateWrite(t *testing.T, id string) provider.ToolCall {
	return toolCall(t, id, "write_file", map[string]string{"path": id, "content": "changed"})
}

func studyGateRequirements(t *testing.T, e *core.Engine, run core.Run, id string) looprules.Requirements {
	t.Helper()
	var result struct{ Research looprules.Requirements }
	if err := json.Unmarshal([]byte(changeResult(t, e, run, id, false)), &result); err != nil {
		t.Fatal(err)
	}
	return result.Research
}

func studyGateRefusal(t *testing.T, e *core.Engine, run core.Run, workspace, id, kind string) string {
	t.Helper()
	msg := changeResult(t, e, run, id, true)
	if !strings.Contains(msg, tools.ErrPermission.Error()) || !strings.Contains(msg, kind) {
		t.Fatalf("%s: want a permission refusal of kind %q: %s", id, kind, msg)
	}
	if _, err := os.Stat(filepath.Join(workspace, id)); !os.IsNotExist(err) {
		t.Fatalf("%s: refused write changed the workspace: %v", id, err)
	}
	return msg
}

func TestStudyGateBeforeFirstChange(t *testing.T) {
	q := searchRequest(t, provider.OAuth, "search", "fresh")
	q.Mode, q.AllowWrite, q.Research, q.MaxTurns = "work", true, true, 8
	q.Loop = core.LoopRequest{Version: 1, Reads: 8}
	if err := os.WriteFile(filepath.Join(q.Workspace, "seed"), []byte("seed"), 0600); err != nil {
		t.Fatal(err)
	}
	fetch := provider.ToolCall{ID: "fetch", Name: "WebFetch", Arguments: json.RawMessage(`{"url":"` + studyGuide + `"}`)}
	second := provider.ToolCall{ID: "second", Name: "WebFetch", Arguments: json.RawMessage(`{"url":"` + studyThird + `"}`)}
	b, _ := recordCalls(
		provider.Turn{ToolCalls: []provider.ToolCall{studyGateBrief(t, "plain"), studyGateWrite(t, "unread-source")}},
		provider.Turn{Hosted: []provider.HostedCall{{Call: fetch, Result: "A board keeps its tasks in columns."}},
			ToolCalls: []provider.ToolCall{studyGateWrite(t, "one-source")}},
		provider.Turn{Hosted: []provider.HostedCall{{Call: second, Result: "A board shows one column per stage."}},
			ToolCalls: []provider.ToolCall{studyGateWrite(t, "no-study")}},
		provider.Turn{ToolCalls: []provider.ToolCall{studyGateBrief(t, "cites-other", studyGuide, studyOther), studyGateWrite(t, "cites-unread")}},
		provider.Turn{ToolCalls: []provider.ToolCall{studyGateBrief(t, "studied", studyGuide+"/#columns"), studyGateWrite(t, "studied-write")}},
		provider.Turn{ToolCalls: []provider.ToolCall{studyGateBrief(t, "later", studyGuide, studyOther), studyGateWrite(t, "later-write")}},
		provider.Turn{Text: "Finished."})
	e := budgetEngine(t, searchBackend{b})
	run := confirmYes(t, e, q, "unread-source")
	if run.State != core.Completed {
		t.Fatalf("%s: %s", run.State, run.Error)
	}
	if req := studyGateRequirements(t, e, run, "plain"); !req.NeedsRead || !req.NeedsStudy {
		t.Fatalf("feature brief before a read: %+v", req)
	}
	studyGateRefusal(t, e, run, q.Workspace, "unread-source", core.ResearchFirst)
	studyGateRefusal(t, e, run, q.Workspace, "one-source", core.ResearchFirst)
	studyGateRefusal(t, e, run, q.Workspace, "no-study", core.StudyFirst)
	if req := studyGateRequirements(t, e, run, "cites-other"); req.NeedsStudy || !slices.Equal(req.StudyUnread, []string{studyOther}) {
		t.Fatalf("study citing an unread page: %+v", req)
	}
	if msg := studyGateRefusal(t, e, run, q.Workspace, "cites-unread", core.StudyReadFirst); !strings.Contains(msg, studyOther) || strings.Contains(msg, studyGuide) {
		t.Fatalf("refusal does not name only the unread page: %s", msg)
	}
	if req := studyGateRequirements(t, e, run, "studied"); req.NeedsStudy || len(req.StudyUnread) != 0 {
		t.Fatalf("study of the read page: %+v", req)
	}
	if req := studyGateRequirements(t, e, run, "later"); req.NeedsStudy || len(req.StudyUnread) != 0 {
		t.Fatalf("a revision reinstated a first-change gate: %+v", req)
	}
	for _, id := range []string{"studied-write", "later-write"} {
		changeResult(t, e, run, id, false)
		if data, err := os.ReadFile(filepath.Join(q.Workspace, id)); err != nil || string(data) != "changed" {
			t.Fatalf("%s did not reach the workspace: %q, %v", id, data, err)
		}
	}
}

func TestStudyGateWaivedWithoutResearch(t *testing.T) {
	q := request(t)
	q.AllowWrite, q.Loop = true, core.LoopRequest{Version: 1, Reads: 8}
	if err := os.WriteFile(filepath.Join(q.Workspace, "seed"), []byte("seed"), 0600); err != nil {
		t.Fatal(err)
	}
	b, _ := recordCalls(provider.Turn{ToolCalls: []provider.ToolCall{studyGateBrief(t, "plain"), studyGateWrite(t, "page")}},
		provider.Turn{Text: "Finished."})
	e := budgetEngine(t, b)
	run := confirmYes(t, e, q, "page")
	if run.State != core.Completed {
		t.Fatalf("%s: %s", run.State, run.Error)
	}
	if req := studyGateRequirements(t, e, run, "plain"); req.NeedsStudy || req.Waiver != looprules.NoResearchTool {
		t.Fatalf("requirements without research: %+v", req)
	}
	changeResult(t, e, run, "page", false)
	if _, err := os.Stat(filepath.Join(q.Workspace, "page")); err != nil {
		t.Fatal(err)
	}
	waivers := 0
	for _, ev := range runEvents(t, e, run.ID) {
		if ev.Kind == "research_waiver" && ev.ResearchWaiver == looprules.NoResearchTool {
			waivers++
		}
	}
	if waivers != 1 {
		t.Fatalf("waiver notices %d, want 1", waivers)
	}
}
