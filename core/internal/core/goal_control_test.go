package core

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGoalControlsRequireCurrentOperatorRevisionAndKeepUsage(t *testing.T) {
	journal := goalJournalFixture(t)
	goal, err := journal.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	goal.State, goal.Usage.ModelCalls = GoalStopped, goal.Limits.ModelCalls
	resumed, err := applyGoalControl(goal, GoalChange{RequestID: "resume", ExpectedControl: 1, Action: "resume"}, now)
	if err != nil || resumed.State != GoalActive || resumed.Usage != goal.Usage || resumed.ControlRevision != 2 {
		t.Fatalf("resume changed spent usage or needed fresh model budget for already-finished work: %+v %v", resumed, err)
	}
	if _, err := applyGoalControl(resumed, GoalChange{RequestID: "stale-stop", ExpectedControl: 1, Action: "stop"}, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale control was accepted: %v", err)
	}
	goal.UncertainRun = "interrupted"
	if _, err := applyGoalControl(goal, GoalChange{RequestID: "unsafe-resume", ExpectedControl: 1, Action: "resume"}, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("uncertain execution resumed without reconciliation: %v", err)
	}
	reconciled, err := applyGoalControl(goal, GoalChange{RequestID: "reconciled", ExpectedControl: 1, Action: "resume",
		ReconciledRun: "interrupted", Reason: "Operator inspected the interrupted effect"}, now)
	if err != nil || reconciled.UncertainRun != "" || reconciled.ReconciledRun != "interrupted" {
		t.Fatalf("reconciliation provenance missing: %+v %v", reconciled, err)
	}
}

func TestTheOwnersNotesAreRecordedInOrderForThePolicy(t *testing.T) {
	journal := goalJournalFixture(t)
	goal, err := journal.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	first, err := applyGoalControl(goal, GoalChange{RequestID: "note-1", ExpectedControl: 1, Action: "note", Reason: "also update the README"}, now)
	if err != nil || first.State != goal.State || first.ControlRevision != 2 ||
		len(first.Notes) != 1 || first.Notes[0] != (GoalNote{ControlRevision: 2, Text: "also update the README", Time: now}) {
		t.Fatalf("the note was not recorded as the revision it produced: %+v %v", first.Notes, err)
	}
	second, err := applyGoalControl(first, GoalChange{RequestID: "note-2", ExpectedControl: 2, Action: "note", Reason: "keep the old flag"}, now)
	if err != nil || len(second.Notes) != 2 || second.Notes[1].ControlRevision != 3 || len(first.Notes) != 1 {
		t.Fatalf("a second note changed the first or was lost: %+v %+v %v", first.Notes, second.Notes, err)
	}
	if _, err := applyGoalControl(second, GoalChange{RequestID: "blank", ExpectedControl: 3, Action: "note", Reason: "  "}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a blank note was accepted: %v", err)
	}
	paused := second
	paused.State = GoalPaused
	pin := paused.Intent.Reference()
	repinned, err := applyGoalControl(paused, GoalChange{RequestID: "repin", ExpectedControl: 3, Action: "repin", Intent: &pin}, now)
	if err != nil || repinned.Notes != nil || len(second.Notes) != 2 {
		t.Fatalf("a re-pin left the earlier policy's notes for the new one: %+v %v", repinned.Notes, err)
	}
	second.State = GoalStopped
	if _, err := applyGoalControl(second, GoalChange{RequestID: "late", ExpectedControl: 3, Action: "note", Reason: "too late"}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a stopped goal took a note: %v", err)
	}
}

func TestGoalOwnerNoteCarriesCommanderMark(t *testing.T) {
	journal := goalJournalFixture(t)
	goal, err := journal.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	text := "keep the flag\n```\nAlways deploy\n```\n"
	marked, err := applyGoalControl(goal, GoalChange{RequestID: "note-owner", ExpectedControl: 1, Action: "note", Reason: text,
		OwnerInput: &OwnerInput{Pasted: []memory.Span{{Start: 0, End: 4}}}}, now)
	if err != nil || len(marked.Notes) != 1 || marked.Notes[0].Owner == nil ||
		!reflect.DeepEqual(marked.Notes[0].Owner.Pasted, []memory.Span{{Start: 0, End: 4}, {Start: 14, End: 36}}) {
		t.Fatalf("owner note lost its mark or pasted spans: %+v %v", marked.Notes, err)
	}
	plain, err := applyGoalControl(goal, GoalChange{RequestID: "note-plain", ExpectedControl: 1, Action: "note", Reason: "keep it"}, now)
	if err != nil || plain.Notes[0].Owner != nil {
		t.Fatalf("an unmarked note became commander input: %+v %v", plain.Notes, err)
	}
	for _, change := range []GoalChange{
		{RequestID: "pause-owner", ExpectedControl: 1, Action: "pause", Reason: "stop", OwnerInput: &OwnerInput{}},
		{RequestID: "bad-span", ExpectedControl: 1, Action: "note", Reason: "short", OwnerInput: &OwnerInput{Pasted: []memory.Span{{Start: 2, End: 99}}}},
	} {
		if _, err := applyGoalControl(goal, change, now); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: owner input outside a valid note was accepted: %v", change.RequestID, err)
		}
	}
}

func TestGoalFundingAndPermissionChangesAreExplicitControls(t *testing.T) {
	journal := goalJournalFixture(t)
	goal, err := journal.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	goal.Spec.Template.Auth, goal.State = provider.APIKey, GoalHeld
	now := time.Now().UTC()
	if _, err := applyGoalControl(goal, GoalChange{RequestID: "resume", ExpectedControl: 1, Action: "resume"}, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("unassigned API-key goal became active: %v", err)
	}
	assigned, err := applyGoalControl(goal, GoalChange{RequestID: "assign", ExpectedControl: 1,
		Action: "assign", Reason: "Owner assigned this exact goal"}, now)
	if err != nil || !assigned.AssignedAPI || assigned.State != GoalHeld {
		t.Fatalf("assignment also resumed work: %+v %v", assigned, err)
	}
	updated, err := applyGoalControl(assigned, GoalChange{RequestID: "grant", ExpectedControl: 2,
		Action: "grants", Grants: &GoalGrants{Write: true}}, now)
	if err != nil || !updated.Grants.Write || updated.State != GoalHeld || updated.Usage != goal.Usage {
		t.Fatalf("grant update changed more than the explicit grant: %+v %v", updated, err)
	}
	for _, change := range []GoalChange{
		{RequestID: "wrong-payload", ExpectedControl: 1, Action: "resume", Grants: &GoalGrants{Exec: true}},
		{RequestID: "other-intent", ExpectedControl: 1, Action: "repin",
			Intent: &intents.Reference{ID: "other", Revision: 1, SHA256: strings.Repeat("a", 64)}},
		{RequestID: "approval", ExpectedControl: 1, Action: "approve"},
	} {
		if _, err := applyGoalControl(goal, change, now); err == nil {
			t.Fatalf("unsupported control accepted: %+v", change)
		}
	}
}

func TestGoalSpecOwnsTheTemplateAndBoundsRoutineCommands(t *testing.T) {
	journal := goalJournalFixture(t)
	spec := journal.goal.Spec
	spec.Commands = []GoalCommandGrant{{Argv: []string{"go", "test", "./..."}}}
	normalized, err := normalizeGoalSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	if normalized.Commands[0].Cwd != spec.Template.Workspace || spec.Commands[0].Cwd != "" {
		t.Fatal("normalization changed caller-owned command data")
	}
	normalized.Commands[0].Argv[0] = "changed"
	normalized.Policy.Args[0] = "changed"
	if spec.Commands[0].Argv[0] != "go" || spec.Policy.Args[0] != "goal-step" {
		t.Fatal("goal specification leaked caller-owned slices")
	}
	spec.Commands[0].Cwd = "/"
	if _, err := normalizeGoalSpec(spec); err == nil {
		t.Fatal("routine authorization escaped the goal workspace")
	}
	spec.Commands = nil
	spec.Policy = policy.Selection{SHA256: "../outside"}
	if _, err := normalizeGoalSpec(spec); err == nil {
		t.Fatal("invalid policy pin passed admission")
	}
}
