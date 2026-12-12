package core

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
)

func TestBackgroundMemoryGoalReflectionKeepsNewerNoteUnresolved(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	g := goalJournalFixture(t).goal
	g.Grants.MemoryWrite, g.Spec.Grants.MemoryWrite, g.Spec.Template.MemoryScope = true, true, "workspace"
	j, err := openGoalJournal(g.Spec.Template.Workspace + "/reflection-goal.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = j.file.Close() })
	if _, err := j.append(GoalEvent{Kind: "admitted", Goal: &g}); err != nil {
		t.Fatal(err)
	}
	store, err := testLedger(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	e := &Engine{ctx: t.Context(), Memory: store, goals: map[string]*goalJournal{g.ID: j}, runs: map[RunID]*activeRun{}}
	key := memory.Key{Scope: "workspace", Workspace: g.Spec.Template.Workspace, ID: "preference-format"}
	var revision uint64
	for i, op := range []string{"add", "revise"} {
		words := []string{"I prefer tables.", "I prefer prose."}[i]
		note := GoalNote{ControlRevision: uint64(i + 2), Text: words, Time: time.Now().UTC(), Owner: &OwnerMark{}}
		g.Notes = append(g.Notes, note)
		ref := RunID("reflection-" + op)
		q := Request{Workspace: key.Workspace, Goal: &GoalReference{ID: g.ID, Purpose: memoryReflectionPurpose}}
		e.runs[ref] = &activeRun{journal: aarJournal(t, Run{ID: ref, State: Completed, Request: q})}
		manifest := GoalReflectOperation{Request: q, Sources: []memory.Source{{GoalID: g.ID, Note: note.ControlRevision}}}
		if revision != 0 {
			manifest.Targets = []GoalMemoryTarget{{Key: key, Revision: revision}}
		}
		payload, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		g.Operation = &GoalOperation{ID: string(ref), Kind: "reflect", Payload: payload}
		g.Memory = &GoalMemoryReport{ReflectionOperationID: string(ref)}
		if _, err := j.append(GoalEvent{Kind: "decision", Goal: &g}); err != nil {
			t.Fatal(err)
		}
		c := memory.ExtractionChange{Op: op, Name: key.ID, Type: "preference", Scope: key.Scope, Kind: "explicit", Content: words,
			Reason: "A lasting preference.", ExpectedRevision: revision, Sources: []memory.ExtractionSource{{GoalID: g.ID, Note: note.ControlRevision, End: len(words)}}}
		var report GoalMemoryReport
		err = rememberTypedLocked(t.Context(), e.recovery.goalRuns(e.runs), e.decideMemoryLocked, memoryCopies{}, j,
			GoalOperation{ID: "remember-" + op, PolicySHA: g.Policy.SHA256}, GoalRememberOperation{ReflectionRunID: ref}, []memory.ExtractionItem{{Change: c}}, &report)
		if err != nil || len(report.Items) != 1 || report.Items[0].State != "applied" {
			t.Fatalf("%s: %+v, %v", op, report, err)
		}
		if got, want := report.Items[0].Status, []string{"adopted", "unresolved"}[i]; got != want {
			t.Fatalf("%s: status=%s, want %s", op, got, want)
		}
		revision = report.Items[0].Revision
	}
}
