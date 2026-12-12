package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/provider"
)

func goalJournalFixture(t *testing.T) *goalJournal {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := intents.Open(filepath.Join(directory, "intents.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	record, err := store.Apply(t.Context(), intents.Change{ID: "intent", Workspace: directory, RequestID: "intake",
		Document: json.RawMessage(`{"version":1,"original":{"text":"Keep the original goal"},"caller":{"kind":"human"},"native":9007199254740993}`)})
	if err != nil {
		t.Fatal(err)
	}
	reference := record.Reference()
	selection := policy.Selection{SHA256: strings.Repeat("a", 64), Args: []string{"goal-step"}}
	limits := GoalLimits{Runs: 4, ModelCalls: 8, Repairs: 2, Decisions: 8, Deadline: time.Now().UTC().Add(time.Hour)}
	spec := GoalSpec{RequestID: "create", Policy: selection, Limits: limits,
		Template: Request{RequestID: "template", Provider: provider.OpenAI, Auth: provider.OAuth,
			Model: "fixture", Workspace: directory, Mode: "plan", Prompt: "Keep the original goal",
			Intent: &reference, MaxTurns: 2, MaxTokens: 128, Timeout: 30}}
	initial := Goal{ID: "goal", ControlRevision: 1, State: GoalActive, CreatedAt: time.Now().UTC(),
		Spec: spec, Intent: record, Policy: selection, Limits: limits}
	journal, err := openGoalJournal(filepath.Join(directory, "goal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := journal.file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error(err)
		}
	})
	if _, err := journal.append(GoalEvent{Kind: "admitted", Goal: &initial, Actor: "local_api", Human: "unverified"}); err != nil {
		t.Fatal(err)
	}
	return journal
}

func goalControlForTest(t *testing.T, journal *goalJournal, state GoalState, action, id string) GoalEvent {
	t.Helper()
	next, err := journal.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	control := GoalChange{RequestID: id, ExpectedControl: next.ControlRevision, Action: action}
	next.State, next.ControlRevision = state, next.ControlRevision+1
	event, err := journal.append(GoalEvent{Kind: "control", Goal: &next, Change: &control, Actor: "local_api", Human: "unverified"})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func TestGoalProgressCannotUndoOperatorPauseOrResetBudget(t *testing.T) {
	journal := goalJournalFixture(t)
	if _, err := journal.append(GoalEvent{Kind: "reserved", Spend: &GoalSpend{RequestID: "model-1", Resource: "model_call", RunID: "run"}}); err != nil {
		t.Fatal(err)
	}
	goalControlForTest(t, journal, GoalPaused, "pause", "pause")
	sequence := journal.goal.Sequence
	if _, err := journal.append(GoalEvent{Kind: "reserved", Spend: &GoalSpend{RequestID: "policy-2", Resource: "decision"}}); err == nil {
		t.Fatal("pause allowed a new policy invocation")
	}
	if journal.goal.Sequence != sequence || journal.goal.Usage.Decisions != 0 {
		t.Fatal("rejected reservation changed the journal")
	}
	if _, err := journal.append(GoalEvent{Kind: "reserved", Spend: &GoalSpend{RequestID: "model-2", Resource: "model_call", RunID: "run"}}); err != nil {
		t.Fatal(err)
	}
	if journal.goal.ControlRevision != 2 || journal.goal.Usage.ModelCalls != 2 {
		t.Fatal("ordinary progress changed the operator revision")
	}
	goalControlForTest(t, journal, GoalStopped, "stop", "stop")
	next, err := journal.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	next.State = GoalActive
	if _, err := journal.append(GoalEvent{Kind: "progress", Goal: &next}); err == nil {
		t.Fatal("automatic progress reversed the operator stop")
	}
	goalControlForTest(t, journal, GoalActive, "resume", "resume")
	if journal.goal.Usage.ModelCalls != 2 || journal.goal.ControlRevision != 4 {
		t.Fatal("explicit resume replenished the budget or lost its revision")
	}
	path := journal.file.Name()
	if err := journal.file.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openGoalJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reopened.file.Close(); err != nil {
			t.Error(err)
		}
	}()
	if reopened.goal.State != GoalActive || reopened.goal.ControlRevision != 4 || reopened.goal.Usage.ModelCalls != 2 {
		t.Fatalf("recovery changed operator state or usage: %+v", reopened.goal)
	}
}

func TestGoalJournalOwnsReceiptsAndPreservesUnknownJSON(t *testing.T) {
	journal := goalJournalFixture(t)
	event := goalControlForTest(t, journal, GoalPaused, "pause", "pause")
	event.Goal.Policy.Args[0] = "changed by caller"
	snapshot, err := journal.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Spec.Policy.Args[0] = "changed snapshot"
	if journal.goal.Policy.Args[0] != "goal-step" || journal.goal.Spec.Policy.Args[0] != "goal-step" {
		t.Fatal("a returned receipt changed the live projection")
	}
	raw, err := json.Marshal(journal.events[0])
	if err != nil {
		t.Fatal(err)
	}
	raw = append(bytes.TrimSuffix(raw, []byte("}")), []byte(`,"future":9007199254740993}`)...)
	path := journal.file.Name()
	if err := journal.file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	reopened, err := openGoalJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reopened.file.Close(); err != nil {
			t.Error(err)
		}
	}()
	encoded, err := json.Marshal(reopened.events[0])
	if err != nil || !bytes.Contains(encoded, []byte(`"future":9007199254740993`)) ||
		!bytes.Contains(encoded, []byte(`"native":9007199254740993`)) {
		t.Fatalf("original goal data was lost: %s %v", encoded, err)
	}
}

func TestGoalJournalRejectsInvalidChangesBeforeWritingAndPoisonsIOFailure(t *testing.T) {
	journal := goalJournalFixture(t)
	before, err := journal.file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	next, err := journal.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	next.Spec.RequestID = "substituted"
	if _, err := journal.append(GoalEvent{Kind: "progress", Goal: &next}); err == nil {
		t.Fatal("goal admission was mutable")
	}
	after, err := journal.file.Stat()
	if err != nil || after.Size() != before.Size() || journal.goal.Sequence != 1 {
		t.Fatalf("invalid projection reached disk: %v", err)
	}
	if err := journal.file.Close(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second"} {
		if _, err := journal.append(GoalEvent{Kind: "reserved", Spend: &GoalSpend{RequestID: id, Resource: "decision"}}); err == nil {
			t.Fatal("failed storage acknowledged a reservation")
		}
	}
	if journal.problem == "" || journal.goal.Sequence != 1 || journal.goal.Usage.Decisions != 0 {
		t.Fatal("failed persistence changed or unpoisoned the live goal")
	}
}
