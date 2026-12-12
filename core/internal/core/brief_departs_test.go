package core_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func departsBriefCall(t *testing.T, id string, departs *looprules.StudyDeparture) provider.ToolCall {
	b := looprules.Brief{Kind: looprules.Change, Goal: "Build the board", ForWhom: "owner", DoneWhen: []string{"works"},
		FilesEstimate: 1, Scale: looprules.Feature, Alternatives: alternativesWays("static", looprules.ByBiv),
		Study: &looprules.Study{Cases: []looprules.StudyCase{{Name: "Board", Takeaway: "Columns", Source: studyGuide, Departs: departs}},
			Design:     looprules.StudyDesign{Choice: "One page", Why: "Small"},
			References: []looprules.StudyReference{{Title: "Guide", URL: studyGuide}}}}
	return toolCall(t, id, "set_brief", b)
}

func departsMoved(t *testing.T, id, beside string) provider.ToolCall {
	call := departsBriefCall(t, id, nil)
	moved := strings.Replace(string(call.Arguments), `"`+beside+`":`, `"departs":{"what":"One list","why":"Phones are narrow"},"`+beside+`":`, 1)
	call.Arguments = json.RawMessage(moved)
	return call
}

func TestBriefStudyDeparture(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	q := request(t)
	q.AllowWrite, q.Loop = true, core.LoopRequest{Version: 1, Reads: 8}
	if err := os.WriteFile(filepath.Join(q.Workspace, "seed"), []byte("seed"), 0600); err != nil {
		t.Fatal(err)
	}
	departure := looprules.StudyDeparture{What: "One list", Why: "Phones are narrow"}
	b, _ := recordCalls(provider.Turn{ToolCalls: []provider.ToolCall{
		departsBriefCall(t, "no-why", &looprules.StudyDeparture{What: "One list"}),
		departsMoved(t, "on-brief", "kind"), departsMoved(t, "on-study", "design"),
		departsBriefCall(t, "departs", &departure), studyGateWrite(t, "page")}},
		provider.Turn{Text: "Finished."})
	e := budgetEngine(t, b)
	run := confirmYes(t, e, q, "page")
	if run.State != core.Completed {
		t.Fatalf("%s: %s", run.State, run.Error)
	}
	if msg := changeResult(t, e, run, "no-why", true); !strings.Contains(msg, tools.ErrArguments.Error()) {
		t.Fatalf("departure without a reason: want an argument refusal: %s", msg)
	}
	for _, id := range []string{"on-brief", "on-study"} {
		if msg := changeResult(t, e, run, id, true); !strings.Contains(msg, core.ErrInvalid.Error()) {
			t.Fatalf("%s: want an invalid-call refusal: %s", id, msg)
		}
	}
	changeResult(t, e, run, "departs", false)
	var recorded []*looprules.StudyDeparture
	for _, ev := range runEvents(t, e, run.ID) {
		if ev.Kind == "brief" && ev.Brief != nil && ev.Brief.Study != nil {
			recorded = append(recorded, ev.Brief.Study.Cases[0].Departs)
		}
	}
	if len(recorded) != 1 || recorded[0] == nil || *recorded[0] != departure {
		t.Fatalf("recorded departures %+v, want only the one with a reason", recorded)
	}
}
