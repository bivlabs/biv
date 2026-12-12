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

func referenceBriefCall(t *testing.T, id, reference string) provider.ToolCall {
	b := looprules.Brief{Kind: looprules.Change, Goal: "Build the board", GoalID: "board", ForWhom: "owner",
		DoneWhen: []string{"works"}, FinishIDs: []string{"works"}, FilesEstimate: 1, Scale: looprules.Feature,
		Unfamiliar: []string{"board"}, Alternatives: alternativesWays("static", looprules.ByBiv),
		Study: &looprules.Study{Cases: []looprules.StudyCase{{Name: "Board", Takeaway: "Columns", Source: studyGuide}},
			Design:     looprules.StudyDesign{Choice: "One page", Why: "Small"},
			References: []looprules.StudyReference{{Title: "Guide", URL: studyGuide}}},
		Choices: []looprules.Choice{{ID: "palette", Class: "taste", Provenance: "technical_default", Reason: "Calm colors", Reference: reference}}}
	return toolCall(t, id, "set_brief", b)
}

func TestBriefTasteReferenceSeen(t *testing.T) {
	q := searchRequest(t, provider.OAuth, "search", "fresh")
	q.Mode, q.AllowWrite, q.Research, q.MaxTurns = "work", true, true, 8
	q.Loop = core.LoopRequest{Version: 1, Reads: 8}
	if err := os.WriteFile(filepath.Join(q.Workspace, "seed"), []byte("seed"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "palette.css")
	if err := os.WriteFile(outside, []byte("body{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(q.Workspace, "linked.css")); err != nil {
		t.Fatal(err)
	}
	fetch := provider.ToolCall{ID: "fetch", Name: "WebFetch", Arguments: json.RawMessage(`{"url":"` + studyGuide + `"}`)}
	b, _ := recordCalls(
		provider.Turn{ToolCalls: []provider.ToolCall{studyGateBrief(t, "plain"), referenceBriefCall(t, "unread-page", studyGuide),
			studyGateWrite(t, "unread-source")}},
		provider.Turn{Hosted: []provider.HostedCall{{Call: fetch, Result: "A board keeps its tasks in columns."}},
			ToolCalls: []provider.ToolCall{referenceBriefCall(t, "missing-file", "styles/site.css"),
				referenceBriefCall(t, "escaping-link", "linked.css"), referenceBriefCall(t, "read-page", studyGuide+"/#colors"),
				referenceBriefCall(t, "present-file", "seed")}},
		provider.Turn{Text: "Finished."})
	e := budgetEngine(t, searchBackend{b})
	run := confirmYes(t, e, q, "unread-source")
	for _, id := range []string{"unread-page", "missing-file", "escaping-link"} {
		if msg := changeResult(t, e, run, id, true); !strings.Contains(msg, tools.ErrArguments.Error()) {
			t.Fatalf("%s: want an argument refusal: %s", id, msg)
		}
	}
	for _, id := range []string{"plain", "read-page", "present-file"} {
		changeResult(t, e, run, id, false)
	}
	var cited []string
	for _, ev := range runEvents(t, e, run.ID) {
		if ev.Kind == "brief" && ev.Brief != nil {
			for _, c := range ev.Brief.Choices {
				cited = append(cited, c.Reference)
			}
		}
	}
	if !slices.Equal(cited, []string{studyGuide + "/#colors", "seed"}) {
		t.Fatalf("recorded references %q, want only the read page and the present file", cited)
	}
}
