package core

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

const memoryProjectInternalShared = "p-aaaaaaaaaaaaaaaa"

func TestMemoryProjectNoteCopyMarksSourcesFromItsCopy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	a, b, c := filepath.Join(root, "a"), filepath.Join(root, "b"), filepath.Join(root, "c")
	e := &Engine{memProjects: map[string]string{b: memoryProjectInternalShared}}
	source := func(workspace, project string) memory.Source {
		return memory.Source{Workspace: workspace, RunID: "R1", Sequence: 1, SHA256: strings.Repeat("a", 64), Project: project}
	}
	meta := &memory.Metadata{Kind: "observed", State: "active", Reason: "fixture",
		Sources: []memory.Source{source(b, ""), source(a, "p-cccccccccccccccc"), source(c, "")}}
	writer := &Run{Request: Request{Workspace: b}}
	got := memoryNoteCopy(e, writer, memory.Change{Key: memory.Key{Scope: "workspace", Workspace: a, ID: "note"}, Metadata: meta, Project: "p-cccccccccccccccc"})
	if got.Project != memoryProjectInternalShared || got.Metadata.Sources[0].Project != memoryProjectInternalShared ||
		got.Metadata.Sources[1].Project != "" || got.Metadata.Sources[2].Project != "" || meta.Sources[0].Project != "" {
		t.Fatalf("a note another copy keeps: %+v %+v", got, got.Metadata.Sources)
	}
	own := memoryNoteCopy(e, writer, memory.Change{Key: memory.Key{Scope: "workspace", Workspace: b, ID: "note"}, Metadata: meta.Clone()})
	if own.Project != memoryProjectInternalShared || own.Metadata.Sources[0].Project != "" {
		t.Fatalf("the copy's own note: %+v %+v", own, own.Metadata.Sources)
	}
	operator := memoryNoteCopy(e, nil, memory.Change{Key: memory.Key{Scope: "workspace", Workspace: a, ID: "note"}, Project: memoryProjectInternalShared})
	typed := memoryNoteCopy(e, writer, memory.Change{Key: memory.Key{Scope: "workspace", Workspace: b, ID: "fact-x"},
		Metadata: &memory.Metadata{V: memory.TypedVersion}, Project: memoryProjectInternalShared})
	user := memoryNoteCopy(e, writer, memory.Change{Key: memory.Key{Scope: "user", ID: "note"}, Project: memoryProjectInternalShared})
	if operator.Project != "" || typed.Project != "" || user.Project != "" {
		t.Fatalf("a note project leaked: operator %q, typed %q, user %q", operator.Project, typed.Project, user.Project)
	}
}

func TestMemoryProjectGoalReflectionTakesTheCopysProject(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	g := goalJournalFixture(t).goal
	g.Spec.Template.MemoryScope, g.Grants.MemoryWrite, g.Spec.Grants.MemoryWrite = "workspace", true, true
	workspace := g.Spec.Template.Workspace
	j, err := openGoalJournal(filepath.Join(t.TempDir(), "goal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.file.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := j.append(GoalEvent{Kind: "admitted", Goal: &g}); err != nil {
		t.Fatal(err)
	}
	store, err := memory.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	pin := g.Intent.Reference()
	sourceRun := Run{ID: "source", State: Completed, Request: Request{Workspace: workspace, Intent: &pin, Goal: &GoalReference{ID: g.ID}}}
	sourceJournal := aarJournal(t, sourceRun, Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "The project uses concise reports."}})
	sourceJournal.mu.Lock()
	sourceEvent, err := sourceJournal.eventLocked(2)
	sourceJournal.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	ref, err := workEventReference(sourceEvent)
	if err != nil {
		t.Fatal(err)
	}
	source := memory.Source{Workspace: workspace, RunID: string(sourceRun.ID), Sequence: 2, SHA256: ref.SHA256}
	reply, err := json.Marshal(map[string]any{"version": 2, "changes": []memory.ExtractionChange{{Op: "add", Type: "lesson",
		Name: "lesson-project", Scope: "workspace", Kind: "observed", Content: "The project uses concise reports.", Reason: "Project observation",
		Sources: []memory.ExtractionSource{{RunID: string(sourceRun.ID), Sequence: 2}}}}})
	if err != nil {
		t.Fatal(err)
	}
	reflectionRun := Run{ID: "reflection", State: Completed, Request: Request{Workspace: workspace, Mode: "plan", MaxTurns: 1, Intent: &pin,
		Goal: &GoalReference{ID: g.ID, OperationID: "reflect", Purpose: memoryReflectionPurpose}}}
	reflection := aarJournal(t, reflectionRun, Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: string(reply)}})
	e := &Engine{ctx: t.Context(), Memory: store, goals: map[string]*goalJournal{g.ID: j},
		runs: map[RunID]*activeRun{sourceRun.ID: {journal: sourceJournal}, reflectionRun.ID: {journal: reflection}}}
	asked := 0
	e.config.MemoryProject = func(_ context.Context, folder string) string {
		asked++
		if !e.mu.TryLock() {
			t.Error("the engine asked for a project while holding its lock")
		} else {
			e.mu.Unlock()
		}
		if folder != workspace {
			return ""
		}
		return memoryProjectInternalShared
	}
	g.Memory = &GoalMemoryReport{State: "proposed", ReflectionRunID: reflectionRun.ID, ReflectionOperationID: "reflect"}
	payload, err := json.Marshal(GoalReflectOperation{Request: reflectionRun.Request, Sources: []memory.Source{source}})
	if err != nil {
		t.Fatal(err)
	}
	g.Operation = &GoalOperation{ID: "reflect", Kind: "reflect", Payload: payload, PolicySHA: g.Policy.SHA256}
	if _, err := j.append(GoalEvent{Kind: "decision", Goal: &g}); err != nil {
		t.Fatal(err)
	}
	reflection.mu.Lock()
	event, err := reflection.eventLocked(2)
	reflection.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := goalEventReceipt(event)
	if err != nil {
		t.Fatal(err)
	}
	var reference GoalReceiptReference
	if err := json.Unmarshal(raw, &reference); err != nil {
		t.Fatal(err)
	}
	if payload, err = json.Marshal(GoalRememberOperation{ReflectionRunID: reflectionRun.ID, Source: reference}); err != nil {
		t.Fatal(err)
	}
	g.Operation = &GoalOperation{ID: "remember", Kind: "remember", RequestID: "remember", PolicySHA: g.Policy.SHA256, Payload: payload}
	if _, err := j.append(GoalEvent{Kind: "decision", Goal: &g}); err != nil {
		t.Fatal(err)
	}
	if result, _, err := e.performGoalOperation(g); err != nil || result.Outcome != "succeeded" {
		t.Fatalf("remember: %+v %v", result, err)
	}
	entry, err := store.Get(memory.Key{Scope: "workspace", Workspace: workspace, ID: "lesson-project"})
	if err != nil || entry.Metadata.Project != memoryProjectInternalShared {
		t.Fatalf("the goal's record did not take its copy's project: %+v %v", entry.Metadata, err)
	}
	if asked != 1 {
		t.Fatalf("the goal's folder was looked up %d times, want once", asked)
	}
}
