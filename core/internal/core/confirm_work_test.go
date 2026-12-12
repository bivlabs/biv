package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

func confirmBriefCall(t *testing.T, id, goalID, goal string, scale looprules.Scale, finish ...string) provider.ToolCall {
	b := looprules.Brief{Kind: looprules.Change, Goal: goal, GoalID: goalID, ForWhom: "owner", FilesEstimate: 1, Scale: scale}
	if scale == looprules.Feature || scale == looprules.NewProduct {
		b.Alternatives = alternativesWays("static", looprules.ByBiv)
	}
	for _, f := range finish {
		b.DoneWhen, b.FinishIDs = append(b.DoneWhen, f+" works"), append(b.FinishIDs, f)
	}
	return toolCall(t, id, "set_brief", b)
}

func confirmEngine(t *testing.T, script map[string][]provider.ToolCall) *core.Engine {
	return budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if last := in.Messages[len(in.Messages)-1]; last.Role == provider.User {
			for key, calls := range script {
				if strings.Contains(last.Content, key) {
					return provider.Turn{ToolCalls: calls}, nil
				}
			}
		}
		return provider.Turn{Text: "done"}, nil
	}})
}

func confirmRequest(t *testing.T, prompt string) core.Request {
	r := request(t)
	r.Loop, r.AllowWrite, r.Prompt = core.LoopRequest{Version: 1}, true, prompt
	if err := os.WriteFile(filepath.Join(r.Workspace, "seed"), []byte("seed"), 0600); err != nil {
		t.Fatal(err)
	}
	return r
}

func confirmCardFor(t *testing.T, e *core.Engine, run core.RunID, call string) core.Event {
	t.Helper()
	return runEvent(t, e, run, func(ev core.Event) bool {
		return ev.Kind == "question_requested" && ev.Question.Purpose == decisions.BriefCheck && ev.Question.ToolCallID == call
	})
}

func confirmReply(t *testing.T, e *core.Engine, run core.RunID, card core.Event, text string) {
	t.Helper()
	a := answerFor(card)
	a.RequestID = "reply-" + card.Question.ID
	if a.Text = text; text == "" {
		a.Choices = []string{protocol.BriefConfirmChoice}
	}
	if _, err := e.AnswerQuestion(t.Context(), run, a); err != nil {
		t.Fatal(err)
	}
}

func confirmCounts(t *testing.T, e *core.Engine, run core.RunID) (cards, confirmed int) {
	t.Helper()
	for _, ev := range runEvents(t, e, run) {
		if ev.Kind == "question_requested" && ev.Question.Purpose == decisions.BriefCheck {
			cards++
		}
		if ev.Kind == "brief_confirmed" {
			confirmed++
		}
	}
	return cards, confirmed
}

func confirmWritten(t *testing.T, r core.Request, name string, want bool) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(r.Workspace, name)); (err == nil) != want {
		t.Fatalf("%s written=%t, want %t: %v", name, err == nil, want, err)
	}
}

func confirmYes(t *testing.T, e *core.Engine, r core.Request, call string) core.Run {
	t.Helper()
	run, err := e.Submit(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	confirmReply(t, e, run.ID, confirmCardFor(t, e, run.ID, call), "")
	return completed(t, e, run.ID)
}

func TestConfirmWorkCardBeforeFirstChange(t *testing.T) {
	r := confirmRequest(t, "alpha")
	e := confirmEngine(t, map[string][]provider.ToolCall{"alpha": {
		confirmBriefCall(t, "brief", "shop", "Build the shop page", looprules.Feature, "list"),
		saveWrite("early", "early"),
		confirmBriefCall(t, "reworded", "shop", "Build a small shop page", looprules.Feature, "list"),
		saveWrite("second", "second"),
	}})
	run, err := e.Submit(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	card := confirmCardFor(t, e, run.ID, "early")
	confirmWritten(t, r, "early", false)
	if s := card.Question.Spec; !s.Required || len(s.Options) != 1 || s.Options[0].ID != protocol.BriefConfirmChoice {
		t.Fatalf("card spec: %+v", s)
	}
	confirmReply(t, e, run.ID, card, "")
	if run = completed(t, e, run.ID); run.State != core.Completed {
		t.Fatalf("%s: %s", run.State, run.Error)
	}
	changeResult(t, e, run, "early", false)
	changeResult(t, e, run, "second", false)
	confirmWritten(t, r, "second", true)
	if cards, confirmed := confirmCounts(t, e, run.ID); cards != 1 || confirmed != 1 {
		t.Fatalf("cards=%d confirmed=%d, want 1 and 1", cards, confirmed)
	}
}

func TestConfirmWorkCorrectionAsksAgain(t *testing.T) {
	r := confirmRequest(t, "alpha")
	e := confirmEngine(t, map[string][]provider.ToolCall{"alpha": {
		confirmBriefCall(t, "brief", "shop", "Build the shop page", looprules.Feature, "list"),
		saveWrite("first", "first"),
		confirmBriefCall(t, "corrected", "shop", "Build the gift list page", looprules.Feature, "list"),
		saveWrite("second", "second"),
	}})
	run, err := e.Submit(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	confirmReply(t, e, run.ID, confirmCardFor(t, e, run.ID, "first"), "Make it a gift list")
	confirmReply(t, e, run.ID, confirmCardFor(t, e, run.ID, "second"), "")
	if run = completed(t, e, run.ID); run.State != core.Completed {
		t.Fatalf("%s: %s", run.State, run.Error)
	}
	if msg := changeResult(t, e, run, "first", true); !strings.Contains(msg, tools.ErrPermission.Error()) || !strings.Contains(msg, "Make it a gift list") {
		t.Fatalf("correction did not reach the model as a refusal: %s", msg)
	}
	confirmWritten(t, r, "first", false)
	changeResult(t, e, run, "second", false)
	if cards, confirmed := confirmCounts(t, e, run.ID); cards != 2 || confirmed != 1 {
		t.Fatalf("cards=%d confirmed=%d, want 2 and 1", cards, confirmed)
	}
}

func TestConfirmWorkCarriesAcrossTurns(t *testing.T) {
	r := confirmRequest(t, "alpha")
	e := confirmEngine(t, map[string][]provider.ToolCall{
		"alpha":   {confirmBriefCall(t, "brief", "shop", "Build the shop page", looprules.Feature, "list"), saveWrite("a", "a")},
		"bravo":   {confirmBriefCall(t, "brief", "shop", "Keep building the shop page", looprules.Feature, "list"), saveWrite("b", "b")},
		"charlie": {confirmBriefCall(t, "brief", "shop", "Keep building the shop page", looprules.Feature, "list", "price"), saveWrite("c", "c")},
		"delta":   {confirmBriefCall(t, "brief", "garden", "Build the garden page", looprules.Feature, "list"), saveWrite("d", "d")},
	})
	first := confirmYes(t, e, r, "a")
	r.SessionID = first.SessionID
	for i, turn := range []struct {
		prompt, write string
		card          bool
	}{{"bravo", "b", false}, {"charlie", "c", true}, {"delta", "d", true}} {
		r.RequestID, r.Prompt = fmt.Sprintf("turn-%d", i+2), turn.prompt
		var run core.Run
		if turn.card {
			run = confirmYes(t, e, r, turn.write)
		} else {
			run = offerRun(t, e, r)
		}
		if run.State != core.Completed {
			t.Fatalf("%s: %s: %s", turn.prompt, run.State, run.Error)
		}
		changeResult(t, e, run, turn.write, false)
		if cards, _ := confirmCounts(t, e, run.ID); (cards == 1) != turn.card || cards > 1 {
			t.Fatalf("%s: %d cards, want card=%t", turn.prompt, cards, turn.card)
		}
	}
}

func TestConfirmWorkNotAsked(t *testing.T) {
	for _, tc := range []struct {
		name    string
		kind    looprules.Kind
		scale   looprules.Scale
		refused string
	}{
		{"small change", looprules.Change, looprules.SmallChange, ""},
		{"answer", looprules.Answer, "", "investigation"},
		{"plan alone", looprules.PlanOnly, looprules.Feature, "investigation"},
		{"unattended", looprules.Change, looprules.Feature, ""},
		{"new product unattended", looprules.Change, looprules.NewProduct, "plan_page"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := confirmRequest(t, "alpha")
			r.Unattended = strings.Contains(tc.name, "unattended")
			b := looprules.Brief{Kind: tc.kind, Goal: "Build the shop page", GoalID: "shop", ForWhom: "owner",
				DoneWhen: []string{"list works"}, FinishIDs: []string{"list"}, FilesEstimate: 1, Scale: tc.scale}
			if tc.scale != looprules.SmallChange && tc.scale != "" {
				b.Alternatives = alternativesWays("static", looprules.ByBiv)
			}
			e := confirmEngine(t, map[string][]provider.ToolCall{"alpha": {toolCall(t, "brief", "set_brief", b), saveWrite("page", "page")}})
			run := offerRun(t, e, r)
			if run.State != core.Completed {
				t.Fatalf("%s: %s", run.State, run.Error)
			}
			msg := changeResult(t, e, run, "page", tc.refused != "")
			if !strings.Contains(msg, tc.refused) {
				t.Fatalf("page: %s", msg)
			}
			if cards, confirmed := confirmCounts(t, e, run.ID); cards != 0 || confirmed != 0 {
				t.Fatalf("cards=%d confirmed=%d, want none", cards, confirmed)
			}
		})
	}
}

func TestConfirmCorrectionStaysOutOfMemoryAlone(t *testing.T) {
	const said, typed = "alpha: I sell used books", "Sell only children's books"
	var reply string
	e := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "extract" {
			return provider.Turn{Text: reply}, nil
		}
		if last := in.Messages[len(in.Messages)-1]; last.Role == provider.User && strings.Contains(last.Content, "alpha") {
			return provider.Turn{ToolCalls: []provider.ToolCall{
				confirmBriefCall(t, "brief", "shop", "Build the shop page", looprules.Feature, "list"), saveWrite("page", "page")}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	r := confirmRequest(t, said)
	r.OwnerInput = &core.OwnerInput{}
	run, err := e.Submit(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	card := confirmCardFor(t, e, run.ID, "page")
	confirmReply(t, e, run.ID, card, typed)
	if run = completed(t, e, run.ID); run.State != core.Completed {
		t.Fatalf("%s: %s", run.State, run.Error)
	}
	message := runEvent(t, e, run.ID, func(ev core.Event) bool {
		return ev.Kind == "message" && ev.Message.Role == provider.User && ev.Message.Content == said
	})
	answer := runEvent(t, e, run.ID, func(ev core.Event) bool {
		return ev.Kind == "question_answered" && ev.Answer.QuestionID == card.Question.ID
	})

	check, err := e.MemorySourceEligibility(t.Context(), core.MemoryEligibilityRequest{Workspace: r.Workspace,
		MemoryExtraction: core.MemoryExtraction{SessionID: run.SessionID, Sources: []core.MemoryEventReference{
			{RunID: run.ID, Sequence: message.Sequence}, {RunID: run.ID, Sequence: answer.Sequence}}}})
	if err != nil {
		t.Fatalf("one card answer failed the whole batch: %v", err)
	}
	if len(check.Sources) != 2 || check.Sources[0].Status != "eligible" || check.Sources[1].Status != "excluded" || check.Sources[1].Reason != "brief_check" {
		t.Fatalf("eligibility: %+v", check.Sources)
	}

	start := strings.Index(said, "I sell used books")
	changes := []memory.ExtractionChange{
		proposed("add", "decision", "decision-shop-stock", "workspace", "explicit", "The shop sells used books.",
			memory.ExtractionSource{RunID: string(run.ID), Sequence: message.Sequence, Start: start, End: start + len("I sell used books")}),
		proposed("add", "decision", "decision-shop-kind", "workspace", "explicit", "The shop sells children's books.",
			memory.ExtractionSource{RunID: string(run.ID), Sequence: answer.Sequence, Start: 0, End: len(typed)}),
	}
	data, err := json.Marshal(map[string]any{"version": 2, "changes": changes})
	if err != nil {
		t.Fatal(err)
	}
	reply = string(data)
	x := request(t)
	x.Workspace, x.RequestID, x.Prompt, x.Mode, x.MaxTurns = r.Workspace, "extract-shop", "extract", "plan", 1
	x.MemoryExtraction = &core.MemoryExtraction{SessionID: run.SessionID, Sources: []core.MemoryEventReference{{RunID: run.ID, Sequence: message.Sequence}}}
	extraction := offerRun(t, e, x)
	if extraction.State != core.Completed {
		t.Fatalf("extraction %s: %s", extraction.State, extraction.Error)
	}
	decision, err := e.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: extraction.ID}, core.MemoryAccess{})
	if err != nil {
		t.Fatal(err)
	}
	if items := decision.Items; len(items) != 2 || items[0].Status != "adopted" || items[1].Status != "rejected" || items[1].Reason != "source_unavailable" {
		t.Fatalf("decision: %+v", items)
	}
}

func TestConfirmWorkAfterInterview(t *testing.T) {
	r := confirmRequest(t, "alpha")
	b := looprules.Brief{Kind: looprules.Change, Goal: "Build the guide", GoalID: "guide", ForWhom: "owner",
		DoneWhen: []string{"guide works"}, FinishIDs: []string{"guide"}, FilesEstimate: 1, Scale: looprules.Feature,
		Alternatives: alternativesWays("static", looprules.ByBiv),
		OpenChoices:  []string{"audience"}, Choices: []looprules.Choice{{ID: "audience", Class: "use", Provenance: "unresolved",
			Reason: "Who reads it changes the page.", Recommended: "me", Paths: []string{"guide"}}}}
	ask := toolCall(t, "audience", "ask_user", struct {
		core.QuestionSpec
		ChoiceID string `json:"choice_id"`
	}{core.QuestionSpec{Title: "Audience", Prompt: "Who will read the guide?", Required: true, Options: []core.QuestionOption{
		{ID: "me", Label: "Just me (Recommended)", Description: "One page for me."},
		{ID: "team", Label: "My team", Description: "Shared with the team."},
	}}, "audience"})
	e := confirmEngine(t, map[string][]provider.ToolCall{"alpha": {toolCall(t, "brief", "set_brief", b), saveWrite("early", "early"), ask, saveWrite("final", "final")}})
	run, err := e.Submit(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	interview := runEvent(t, e, run.ID, func(ev core.Event) bool { return ev.Kind == "question_requested" })
	if interview.Question.Purpose != "" || interview.Question.ToolCallID != "audience" {
		t.Fatalf("the first card was not the interview: %+v", interview.Question)
	}
	a := answerFor(interview)
	a.Choices = []string{"me"}
	if _, err := e.AnswerQuestion(t.Context(), run.ID, a); err != nil {
		t.Fatal(err)
	}
	confirmReply(t, e, run.ID, confirmCardFor(t, e, run.ID, "final"), "")
	if run = completed(t, e, run.ID); run.State != core.Completed {
		t.Fatalf("%s: %s", run.State, run.Error)
	}
	if msg := changeResult(t, e, run, "early", true); !strings.Contains(msg, tools.ErrPermission.Error()) {
		t.Fatalf("early: %s", msg)
	}
	confirmWritten(t, r, "early", false)
	changeResult(t, e, run, "final", false)
}
