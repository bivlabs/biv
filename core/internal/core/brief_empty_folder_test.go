package core_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func existingBriefRequest(t *testing.T) core.Request {
	t.Helper()
	r := request(t)
	if err := os.WriteFile(filepath.Join(r.Workspace, "seed"), []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestBriefEmptyFolderScale(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, goalID := range []string{"", "board"} {
		t.Run("goal="+goalID, func(t *testing.T) {
			q := searchRequest(t, provider.OAuth, "search", "fresh")
			q.Mode, q.AllowWrite, q.Research, q.Unattended, q.MaxTurns = "work", true, true, true, 8
			q.Loop = core.LoopRequest{Version: 1, Reads: 8}
			b := looprules.Brief{Kind: looprules.Change, Goal: "Build a board", ForWhom: "team", GoalID: goalID,
				DoneWhen: []string{"Cards appear"}, FilesEstimate: 1, PlanPage: "Build and check the board.", Scale: looprules.SmallChange}
			if goalID != "" {
				b.FinishIDs = []string{"cards"}
			}
			small, later := toolCall(t, "small", "set_brief", b), toolCall(t, "later", "set_brief", b)
			existing := existingBriefRequest(t)
			existing.Loop.Version = 1
			control, _ := recordCalls(provider.Turn{ToolCalls: []provider.ToolCall{small}}, provider.Turn{Text: "Done."})
			controlEngine := budgetEngine(t, control)
			if r := studyGateRequirements(t, controlEngine, offerRun(t, controlEngine, existing), "small"); r.Scale != looprules.SmallChange {
				t.Fatalf("existing project: scale=%s", r.Scale)
			}
			b.Scale, b.Alternatives = looprules.NewProduct, alternativesWays("static", looprules.ByBiv)
			product := toolCall(t, "product", "set_brief", b)
			fetch := func(id, url string) provider.HostedCall {
				return provider.HostedCall{Call: toolCall(t, id, "WebFetch", map[string]string{"url": url}), Result: "Boards use cards."}
			}
			b.Study = &looprules.Study{Cases: []looprules.StudyCase{{Name: "List", Takeaway: "Order", Source: studyGuide},
				{Name: "Wall", Takeaway: "Columns", Source: studyOther}, {Name: "Queue", Takeaway: "Priority", Source: studyGuide}},
				References: []looprules.StudyReference{{Title: "Guide", URL: studyGuide}, {Title: "Examples", URL: studyOther}},
				Design:     looprules.StudyDesign{Choice: "Columns", Why: "Show progress"}}
			model, _ := recordCalls(provider.Turn{ToolCalls: []provider.ToolCall{small, product}},
				provider.Turn{Hosted: []provider.HostedCall{fetch("one", studyGuide)}, ToolCalls: []provider.ToolCall{productWithID(product, "one-page")}},
				provider.Turn{Hosted: []provider.HostedCall{fetch("two", studyOther)}, ToolCalls: []provider.ToolCall{productWithID(product, "two-pages")}},
				provider.Turn{ToolCalls: []provider.ToolCall{toolCall(t, "studied", "set_brief", b), saveWrite("write", "board"), later}},
				provider.Turn{Text: "Done."})
			e := budgetEngine(t, searchBackend{model})
			run := offerRun(t, e, q)
			for _, id := range []string{"small", "later"} {
				var refusal struct{ Reason string }
				if err := json.Unmarshal([]byte(changeResult(t, e, run, id, true)), &refusal); err != nil || refusal.Reason != "empty_folder_small_change" {
					t.Fatalf("%s: reason=%q err=%v", id, refusal.Reason, err)
				}
			}
			for _, id := range []string{"product", "one-page", "two-pages", "studied"} {
				r := studyGateRequirements(t, e, run, id)
				if r.Scale != looprules.NewProduct || r.NeedsStudy != (id != "studied") || r.NeedsRead != (id == "product" || id == "one-page") {
					t.Fatalf("%s: scale=%s study=%t read=%t", id, r.Scale, r.NeedsStudy, r.NeedsRead)
				}
			}
			changeResult(t, e, run, "write", false)
			if last, err := core.LastBrief(e, run.ID); err != nil || last == nil || last.Study == nil || !looprules.ConfirmsFirst(*last) {
				t.Fatalf("last brief: %+v, %v", last, err)
			}
		})
	}
}

func productWithID(call provider.ToolCall, id string) provider.ToolCall {
	call.ID = id
	return call
}

func TestFallbackBriefFolderScale(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, scale := range []looprules.Scale{looprules.NewProduct, looprules.SmallChange} {
		t.Run(string(scale), func(t *testing.T) {
			var q core.Request
			if scale == looprules.SmallChange {
				q = existingBriefRequest(t)
			} else {
				q = request(t)
			}
			q.Loop, q.AllowWrite, q.Unattended = core.LoopRequest{Version: 1, Reads: 4}, true, true
			model, _ := recordCalls(provider.Turn{ToolCalls: []provider.ToolCall{saveWrite("first", "board"), saveWrite("fallback", "board"),
				studyBrief(t, scale), saveWrite("retry", "board")}}, provider.Turn{Text: "Done."})
			e := budgetEngine(t, model)
			run := offerRun(t, e, q)
			var scales []looprules.Scale
			for _, ev := range runEvents(t, e, run.ID) {
				if ev.Brief != nil {
					scales = append(scales, ev.Brief.Scale)
				}
			}
			if len(scales) != 2 || scales[0] != scale || scales[1] != scale {
				t.Fatalf("fallback and revised scales=%v, want both %s", scales, scale)
			}
			changeResult(t, e, run, "retry", false)
		})
	}
}
