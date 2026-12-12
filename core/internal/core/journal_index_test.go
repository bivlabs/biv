package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
)

func indexFixture(t *testing.T, events []Event) (*journal, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "indexed.jsonl")
	var data strings.Builder
	for i, event := range events {
		event.Sequence, event.RunID = uint64(i+1), "indexed"
		if event.Run != nil {
			run := *event.Run
			run.ID, run.Sequence = "indexed", event.Sequence
			event.Run = &run
		}
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		data.WriteString(strings.TrimSuffix(string(raw), "}"))
		data.WriteString(",\"future\":{\"integer\":9007199254740993}}\n")
	}
	if err := os.WriteFile(path, []byte(data.String()), 0600); err != nil {
		t.Fatal(err)
	}
	j, err := openJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error(err)
		}
	})
	return j, path
}

func TestJournalIndexPresenceAndTerminalCutSurviveReopen(t *testing.T) {
	text := strings.Repeat("x", (64<<10)-1) + "\u00e9tail"
	run := Run{SessionID: "session", SessionIndex: 1, State: Running}
	j, path := indexFixture(t, []Event{
		{Kind: "state", Run: &run},
		{Kind: "future_payload", Message: &provider.Message{Role: provider.Assistant, Content: text},
			Review: &ReviewRecord{RequestID: "review"}},
	})
	run = j.run
	run.State = Completed
	j.mu.Lock()
	terminal, err := j.appendLocked(Event{Kind: "future_terminal", Run: &run})
	j.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := j.append(Event{Kind: "future_payload",
		Message: &provider.Message{Role: provider.Assistant, Content: "later metadata"},
		Review:  &ReviewRecord{RequestID: "review"}}); err != nil {
		t.Fatal(err)
	}
	check := func(j *journal) {
		t.Helper()
		result, _ := resultFrom(&activeRun{journal: j})
		if result.Run.Sequence != terminal.Sequence || result.Run.State != Completed ||
			!result.Truncated || len(result.Output) != (64<<10)-1 || !utf8.ValidString(result.Output) ||
			result.Output != strings.Repeat("x", (64<<10)-1) {
			t.Fatalf("terminal result projection changed: sequence=%d length=%d truncated=%t",
				result.Run.Sequence, len(result.Output), result.Truncated)
		}
		if j.index.first("review", "review") != 2 || j.index.latest("review", "review") != 4 ||
			j.index.terminalSequence != terminal.Sequence {
			t.Fatal("presence-only receipt or terminal index changed")
		}
		engine := &Engine{runs: map[RunID]*activeRun{"indexed": {journal: j}}}
		receipt, err := engine.Review(t.Context(), "indexed", ReviewRequest{RequestID: "review"})
		if err != nil || receipt.Sequence != 2 {
			t.Fatalf("first original review not returned: %+v %v", receipt, err)
		}
		raw, err := json.Marshal(receipt)
		if err != nil || !strings.Contains(string(raw), `"future":{"integer":9007199254740993}`) {
			t.Fatalf("receipt lost original fields: %s %v", raw, err)
		}
	}
	check(j)
	if err := j.close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.close()
	check(reopened)
}

func TestJournalIndexPendingInstructionsMatchReplay(t *testing.T) {
	events := []Event{
		{Kind: "instruction_applied", Instruction: &Instruction{RequestID: "already", Text: "applied"}},
		{Kind: "instruction_queued", Instruction: &Instruction{RequestID: "already", Text: "later"}},
		{Kind: "instruction_queued", Instruction: &Instruction{RequestID: "pending", Text: "first"}},
		{Kind: "future", Instruction: &Instruction{RequestID: "ignored", Text: "not queued"}},
		{Kind: "instruction_queued", Instruction: &Instruction{RequestID: "pending", Text: "second"}},
	}
	j := &journal{}
	for i, event := range events {
		event.Sequence = uint64(i + 1)
		j.indexEvent(event)
	}
	want := pendingInstructions(events)
	if len(j.index.pending) != len(want) || j.index.instructionBytes != len("laterfirstsecond") {
		t.Fatal("pending or byte projection differs from replay")
	}
	for i, pending := range j.index.pending {
		if !reflect.DeepEqual(*events[pending.sequence-1].Instruction, want[i]) {
			t.Fatal("queued instruction order changed")
		}
	}
	j.indexEvent(Event{Sequence: 6, Kind: "instruction_applied", Instruction: &Instruction{RequestID: "pending"}})
	if len(j.index.pending) != 0 || j.index.first("instruction", "pending") != 3 {
		t.Fatal("applying an instruction lost its original receipt or left it pending")
	}
}

func TestJournalIndexReadErrorsNeverBecomeMissingReceipts(t *testing.T) {
	hash := strings.Repeat("0", 64)
	approval := ApprovalDecision{RequestID: "decision", ApprovalID: "approval", RequestedSequence: 1, SHA256: hash, Decision: "approve"}
	answer := QuestionAnswer{RequestID: "answer", QuestionID: "question", RequestedSequence: 1, SHA256: hash, Text: "yes"}
	edit := LSPEditDecision{RequestID: "edit", ReviewSequence: 1, SHA256: hash, Decision: "approve"}
	run := Run{SessionID: "session", SessionIndex: 1, State: Completed}
	j, _ := indexFixture(t, []Event{
		{Kind: "state", Run: &run},
		{Kind: "future", Review: &ReviewRecord{RequestID: "review"}},
		{Kind: "approval_decided", ApprovalDecision: &approval},
		{Kind: "question_answered", Answer: &answer},
		{Kind: "future", LSPEditReceipt: &LSPEditReceipt{Input: edit, State: "attempted"}},
		{Kind: "future", LSPEditReceipt: &LSPEditReceipt{Input: edit, State: "applied"}},
		{Kind: "instruction_queued", Instruction: &Instruction{RequestID: "instruction", Text: "retained"}},
	})
	engine := &Engine{runs: map[RunID]*activeRun{"indexed": {journal: j, ctx: context.Background()}}, graphs: make(map[string]*graphRun)}
	receipt, err := engine.DecideLSPEdit(t.Context(), "indexed", edit)
	if err != nil || receipt.Sequence != 6 || receipt.LSPEditReceipt.State != "applied" {
		t.Fatalf("latest presence-only LSP receipt changed: %+v %v", receipt, err)
	}
	if err := j.file.Close(); err != nil {
		t.Fatal(err)
	}
	checks := map[string]func() error{
		"review": func() error {
			_, err := engine.Review(t.Context(), "indexed", ReviewRequest{RequestID: "review"})
			return err
		},
		"approval": func() error {
			_, err := engine.DecideApproval(t.Context(), "indexed", approval)
			return err
		},
		"answer": func() error {
			_, err := engine.AnswerQuestion(t.Context(), "indexed", answer)
			return err
		},
		"edit": func() error {
			_, err := engine.DecideLSPEdit(t.Context(), "indexed", edit)
			return err
		},
		"instruction": func() error {
			_, err := j.enqueueInstruction(Instruction{RequestID: "instruction", Text: "retained"}, nil)
			return err
		},
		"graph recovery": engine.recoverGraphsLocked,
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			if err := check(); !errors.Is(err, os.ErrClosed) {
				t.Fatalf("unreadable committed record became another outcome: %v", err)
			}
		})
	}
	if state, _, err := engine.Status("indexed"); err != nil || state.Sequence != 7 {
		t.Fatalf("state lookup unexpectedly read history: %+v %v", state, err)
	}
}

func TestJournalIndexSettlementAndFailedCommit(t *testing.T) {
	run := Run{SessionID: "session", SessionIndex: 1, State: Running}
	run.Request.AutoSkills = &AutoSkillPolicy{Candidates: []skills.Ref{
		{Scope: "workspace", ID: "sample", SHA256: strings.Repeat("a", 64)},
	}, MaxCalls: 1, MaxBytes: 4096}
	prepared := SkillSelection{Outcome: "prepared", MaxCalls: 1, MaxBytes: 4096,
		Candidates: []skills.Descriptor{{Scope: "workspace", ID: "sample"}}}
	j, _ := indexFixture(t, []Event{
		{Kind: "state", Run: &run},
		{Kind: "skill_selection", SkillSelection: &prepared},
	})
	instruction := Instruction{RequestID: "steer", Text: "finish this first"}
	receipt, err := j.enqueueInstruction(instruction, nil)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := j.settle(t.Context(), nil, nil); err != nil || done {
		t.Fatalf("pending instruction was lost at settlement: %t %v", done, err)
	}
	if j.run.Sequence != receipt.Sequence {
		t.Fatal("pending input allowed premature finalization records")
	}
	messages, err := j.applyInstructions(t.Context())
	if err != nil || len(messages) != 1 || messages[0].Content != instruction.Text {
		t.Fatalf("queued instruction was not applied: %+v %v", messages, err)
	}
	if done, err := j.settle(t.Context(), &CompletionAudit{}, nil); err != nil || !done {
		t.Fatalf("drained instruction prevented settlement: %t %v", done, err)
	}
	if j.index.first("skill_selection", "not-used") != receipt.Sequence+2 || j.index.audit != j.run.Sequence-1 {
		t.Fatal("settlement omitted bookkeeping or moved the completion audit")
	}
	repeated, err := j.enqueueInstruction(instruction, nil)
	if err != nil || !reflect.DeepEqual(repeated, receipt) {
		t.Fatalf("completed run lost original instruction receipt: %+v %v", repeated, err)
	}
	sequence := j.run.Sequence
	if err := j.file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := j.append(Event{Kind: "question_requested", Question: &QuestionRequest{ID: "uncommitted"}}); err == nil {
		t.Fatal("closed journal accepted a receipt")
	}
	if j.run.Sequence != sequence || j.index.questionCount != 0 || len(j.index.activityPending) != 0 {
		t.Fatal("failed commit published projection state")
	}
}
