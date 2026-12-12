package core

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/agent/looprules"
	"github.com/bivlabs/biv/core/internal/provider"
)

func ChecklistInputAtForTest(e *Engine, id RunID, through uint64) (provider.Input, error) {
	e.mu.Lock()
	j := e.runs[id].journal
	r, _ := j.state()
	e.mu.Unlock()
	state, err := replayHistory([]historyRun{{run: r, journal: j, through: through}}, false)
	if err != nil {
		return provider.Input{}, err
	}
	return provider.Input{System: state.prefix.System, Tools: state.prefix.Tools, Messages: state.messages}, nil
}

func TestUnknownEffectRemainsHeldAcrossTwoContinuations(t *testing.T) {
	journalFor := func(id RunID) *journal {
		j, err := openJournal(filepath.Join(t.TempDir(), "run.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := j.close(); err != nil {
				t.Error(err)
			}
		})
		r := Run{ID: id, State: Running, Request: Request{Loop: LoopRequest{Version: 1}}}
		if err := j.append(Event{Kind: "state", Run: &r}); err != nil {
			t.Fatal(err)
		}
		return j
	}
	j := journalFor("original")
	for _, ev := range []Event{
		{Kind: "brief", Brief: &looprules.Brief{Kind: looprules.Change, Goal: "page", ForWhom: "owner", DoneWhen: []string{"saved"}}},
		{Kind: "todo", Todo: []looprules.Todo{{ID: "A", Title: "save", Status: looprules.Doing}}},
		{Kind: "tool_started", ToolCall: &provider.ToolCall{ID: "call", Name: "write_file", Arguments: []byte(`{"path":"page","content":"x"}`)}},
		{Kind: "file_write_started", File: &FileWriteEvidence{ToolCallID: "call", Path: "page"}},
		{Kind: "todo", Todo: []looprules.Todo{{ID: "A", Title: "save", Status: looprules.Done}}},
	} {
		if err := j.append(ev); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []RunID{"resume1", "resume2"} {
		next := journalFor(id)
		if _, err := resumeChecklist(historyRun{run: j.run, journal: j}, next); !errors.Is(err, ErrConflict) {
			t.Fatalf("%s allowed unknown effect: %v", id, err)
		}
		cut, err := checklistAt(next)
		if err != nil || cut == nil || len(cut.Done) != 0 || len(cut.Remaining) != 0 || len(cut.Held) != 1 || cut.Held[0] != "A" || len(cut.Effects) != 1 || cut.Effects[0].Run != "original" || !cut.Effects[0].Unknown {
			t.Fatalf("lost hold: %+v %v", cut, err)
		}
		j = next
	}
}

func TestChecklistRegressionNeedsExplicitStepChange(t *testing.T) {
	l := loopIndex{}
	step := looprules.Todo{ID: "A", Title: "save", Status: looprules.Done}
	l.observe(Event{Kind: "todo", Todo: []looprules.Todo{step}})
	l.observe(Event{Kind: "todo", Todo: []looprules.Todo{}})
	step.Status = looprules.Pending
	ev := Event{Kind: "todo", Todo: []looprules.Todo{step}}
	if err := checkRevision(&l, ev); err == nil {
		t.Fatal("completed ID reintroduced as pending")
	}
	l.observe(Event{Kind: "instruction_applied", Owner: &OwnerMark{}, Message: &provider.Message{Role: provider.User, Content: "reopen step A"}})
	if err := checkRevision(&l, ev); err != nil {
		t.Fatal(err)
	}
	l.observe(ev)
	if l.steps.Completed["A"] || l.steps.revised != "" {
		t.Fatal("explicit change not consumed")
	}
}
