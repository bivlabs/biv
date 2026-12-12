package core_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestBriefKeepsOnlyConsequentialOwnerChoices(t *testing.T) {
	for _, origin := range []string{"brief", "skipped-before-default"} {
		t.Run(origin, func(t *testing.T) {
			r := existingBriefRequest(t)
			r.Loop.Version, r.AllowWrite = 1, true
			r.Prompt = "Build a visitor book for 12 West Street. Consider library L."
			b := looprules.Brief{Kind: looprules.Change, Scale: looprules.SmallChange, GoalID: "visitor-book", Goal: "Collect visits", ForWhom: "Visitors",
				DoneWhen: []string{"The card shows the address", "Visits follow the storage policy"}, FinishIDs: []string{"address-card", "storage-policy"},
				FilesEstimate: 6, PlanPage: "Build the address card and storage.", OpenChoices: []string{"storage"},
				Choices: []looprules.Choice{
					{ID: "address", Class: "fact", Provenance: "request", Reason: "12 West Street"},
					{ID: "library", Class: "technical", Provenance: "technical_default", Reason: "Use the existing parser, not library L."},
					{ID: "storage", Class: "use", Provenance: "unresolved", Reason: "Visitors may want shared or private entries.",
						Recommended: "private", Paths: []string{"entries"}},
				}}
			ask := func(callID, choiceID, first string) provider.ToolCall {
				secondLabel := "Shared"
				if callID == "two-recs" {
					secondLabel += " (Recommended)"
				}
				return toolCall(t, callID, "ask_user", struct {
					core.QuestionSpec
					ID string `json:"choice_id"`
				}{core.QuestionSpec{Title: "Visitors", Prompt: "Where should visits be kept?", Required: true,
					Options: []core.QuestionOption{{ID: first, Label: "This device (Recommended)", Description: "Keep entries here."},
						{ID: "shared", Label: secondLabel, Description: "Share across devices."}}}, choiceID})
			}
			brief := toolCall(t, "brief", "set_brief", b)
			var calls []provider.ToolCall
			if origin == "skipped-before-default" {
				calls = append(calls, ask("first", "storage", "private"), saveWrite("missing", "entries/a"), saveWrite("default", "entries/a"))
			}
			calls = append(calls, brief, ask("known", "address", "street"), ask("tech", "library", "lib"),
				ask("wrong-rec", "storage", "other"), ask("two-recs", "storage", "private"))
			if origin == "brief" {
				calls = append(calls, ask("first", "storage", "private"))
			}
			revised := b
			revised.OpenChoices, revised.Choices = nil, nil
			calls = append(calls, toolCall(t, "forget", "set_brief", revised), saveWrite("blocked", "entries/a"),
				saveWrite("independent", "card"), saveWrite("blocked-again", "entries/b"), ask("again", "storage", "private"),
				saveWrite("allowed", "entries/b"), ask("duplicate", "storage", "private"), ask("ordinary", "invented", "one"))
			adapter, _ := recordCalls(provider.Turn{ToolCalls: calls}, provider.Turn{Text: "done"})
			e := budgetEngine(t, adapter)
			run, err := e.Submit(t.Context(), r)
			if err != nil {
				t.Fatal(err)
			}
			var cursor uint64
			for _, id := range []string{"first", "again", "ordinary"} {
				ev := runEvent(t, e, run.ID, func(ev core.Event) bool {
					return ev.Sequence > cursor && (ev.Question != nil || ev.Run != nil && ev.Run.State != core.Running)
				})
				cursor = ev.Sequence
				q := ev.Question
				if q == nil || q.ToolCallID != id {
					t.Fatalf("wanted %s, got %+v", id, ev)
				}
				list, err := e.Questions(run.ID)
				if err != nil || len(slices.DeleteFunc(list, func(v core.QuestionView) bool { return v.State != "pending" })) != 1 {
					t.Fatalf("pending questions: %+v (%v)", list, err)
				}
				ans := answerFor(ev)
				ans.RequestID = id
				if id != "ordinary" {
					if q.ChoiceID != "storage" || !q.Spec.Required || len(q.Spec.Options) < 2 || q.Spec.Options[0].ID != b.Choices[2].Recommended {
						t.Fatalf("choice identity or recommendation: %+v", q)
					}
				} else if q.ChoiceID != "" || q.Spec.Required {
					t.Fatalf("invented mid-work choice was honored: %+v", q)
				}
				if id == "again" {
					if data, err := os.ReadFile(filepath.Join(r.Workspace, "card")); err != nil || string(data) != "saved" {
						t.Fatalf("independent mutation: %q %v", data, err)
					}
					for _, path := range []string{"entries/a", "entries/b"} {
						if _, err := os.Stat(filepath.Join(r.Workspace, path)); !os.IsNotExist(err) {
							t.Fatalf("dependent mutation before answer: %s %v", path, err)
						}
					}
				}
				if id == "again" {
					ans.Choices = []string{"shared"}
				} else {
					ans.Skipped = true
				}
				if _, err := e.AnswerQuestion(t.Context(), run.ID, ans); err != nil {
					t.Fatal(err)
				}
			}
			run = completed(t, e, run.ID)
			if run.State != core.Completed {
				t.Fatalf("state: %s %s", run.State, run.Error)
			}
			for _, id := range []string{"known", "tech", "wrong-rec", "two-recs", "forget", "blocked", "blocked-again", "duplicate"} {
				changeResult(t, e, run, id, true)
			}
			changeResult(t, e, run, "allowed", false)
			if data, err := os.ReadFile(filepath.Join(r.Workspace, "entries/b")); err != nil || string(data) != "saved" {
				t.Fatalf("dependent mutation after answer: %q %v", data, err)
			}
			var briefs []*looprules.Brief
			for _, ev := range runEvents(t, e, run.ID) {
				if ev.Brief != nil {
					briefs = append(briefs, ev.Brief)
				}
			}
			if origin == "skipped-before-default" {
				if len(briefs) != 2 || briefs[0].Goal != r.Prompt || !slices.Equal(briefs[0].OpenChoices, []string{"storage"}) {
					t.Fatalf("default lost pending choice: %+v", briefs)
				}
				briefs = briefs[1:]
			}
			if len(briefs) != 1 || briefs[0].GoalID != b.GoalID || !slices.Equal(briefs[0].FinishIDs, b.FinishIDs) || !slices.Equal(briefs[0].OpenChoices, []string{"storage"}) {
				t.Fatalf("recorded brief: %+v", briefs)
			}
		})
	}
}
