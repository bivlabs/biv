package core

import (
	"errors"
	"fmt"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

func confirmWriteCall() provider.ToolCall {
	return provider.ToolCall{ID: "write", Name: "write_file", Arguments: []byte(`{"path":"page","content":"saved"}`)}
}

func TestConfirmWorkRefusesPlainlyAtQuestionLimit(t *testing.T) {
	run := Run{ID: "limit", State: Running, Request: Request{Workspace: t.TempDir(), Loop: LoopRequest{Version: 1}}}
	events := []Event{
		{Kind: "context_prefix", Prefix: &ContextPrefix{Tools: []provider.Tool{{Name: "ask_user"}}}},
		{Kind: "brief", Brief: &looprules.Brief{Kind: looprules.Change, Goal: "Build the shop page", GoalID: "shop", ForWhom: "owner",
			DoneWhen: []string{"list works"}, FinishIDs: []string{"list"}, FilesEstimate: 1, Scale: looprules.Feature}},
	}
	for i := range decisions.MaxQuestions {
		events = append(events, Event{Kind: "question_requested", Question: &QuestionRequest{ID: fmt.Sprintf("q%d", i)}})
	}
	j := aarJournal(t, run, events...)
	e := &Engine{runs: map[RunID]*activeRun{run.ID: {journal: j}}}
	err := confirmWork(t.Context(), runTools{engine: e, run: run}, confirmWriteCall(), registry.WriteGrant)
	if !errors.Is(err, tools.ErrPermission) {
		t.Fatalf("want a plain permission refusal at the question limit, got %v", err)
	}
	if n := j.index.questionCount; n != decisions.MaxQuestions {
		t.Fatalf("a card opened past the limit: %d questions", n)
	}
}

func TestConfirmWorkLeavesHelperRunsAlone(t *testing.T) {
	r := runTools{run: Run{ID: "helper", ParentRunID: "lead", Request: Request{Loop: LoopRequest{Version: 1}}}}
	if err := confirmWork(t.Context(), r, confirmWriteCall(), registry.WriteGrant); err != nil {
		t.Fatal(err)
	}
}

func TestConfirmAnswerIsNoMemorySource(t *testing.T) {
	for _, purpose := range []string{decisions.BriefCheck, ""} {
		t.Run(fmt.Sprintf("purpose=%q", purpose), func(t *testing.T) {
			f := newApplicabilityFixture(t)
			run := Run{ID: RunID("card" + purpose), State: Completed, Request: Request{Workspace: f.key.Workspace, MemoryScope: "workspace", Loop: LoopRequest{Version: 1}}}
			q := QuestionRequest{ID: "card", ToolCallID: "write", Purpose: purpose,
				Spec: QuestionSpec{Title: "Card", Prompt: "Card", Options: []QuestionOption{{ID: protocol.BriefConfirmChoice, Label: "Yes"}}}}
			a := QuestionAnswer{RequestID: "owner-answer", QuestionID: q.ID, Text: "Make it a gift list"}
			f.e.runs[run.ID] = &activeRun{journal: aarJournal(t, run, Event{Kind: "question_requested", Question: &q},
				Event{Kind: "question_answered", Answer: &a, Owner: &OwnerMark{}})}
			_, err := f.e.sourceFactsLocked(t.Context(), memory.Source{RunID: string(run.ID), Sequence: 3})
			if refused := errors.Is(err, memory.ErrInvalid); refused != (purpose == decisions.BriefCheck) || !refused && err != nil {
				t.Fatalf("purpose %q: %v", purpose, err)
			}
		})
	}
}
