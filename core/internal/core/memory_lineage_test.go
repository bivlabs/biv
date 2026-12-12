package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestMemorySourceBatchTraversesLongCleanHistoryWithoutExponentialReplay(t *testing.T) {
	store, err := memory.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	workspace := t.TempDir()
	e := &Engine{ctx: t.Context(), Memory: store, runs: map[RunID]*activeRun{}}
	var sources []MemoryEventReference
	for i := 1; i <= 40; i++ {
		id := RunID(fmt.Sprintf("history-%d", i))
		run := Run{ID: id, SessionID: "history", SessionIndex: i, State: Completed, Request: Request{Workspace: workspace}}
		e.runs[id] = &activeRun{journal: aarJournal(t, run,
			Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "First result."}},
			Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "Second result."}})}
		sources = append(sources, MemoryEventReference{RunID: id, Sequence: 2}, MemoryEventReference{RunID: id, Sequence: 3})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result, err := e.MemorySourceEligibility(ctx, MemoryEligibilityRequest{Workspace: workspace,
		MemoryExtraction: MemoryExtraction{SessionID: "history", Sources: sources}})
	if err != nil || len(result.Sources) != len(sources) {
		t.Fatalf("valid history was not available: %v", err)
	}
	for _, source := range result.Sources {
		if source.Status != "eligible" {
			t.Fatalf("clean history was restricted: %+v", source)
		}
	}
}

func TestMemorySourceBatchKeepsInheritedRestrictionAcrossRepeatedSourcesAndGoalCycles(t *testing.T) {
	store, err := memory.OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	goal := goalJournalFixture(t)
	workspace := goal.goal.Spec.Template.Workspace
	e := &Engine{ctx: t.Context(), Memory: store, runs: map[RunID]*activeRun{}, goals: map[string]*goalJournal{"goal": goal}}
	add := func(id RunID, source RunID, goalID string) {
		run := Run{ID: id, SessionID: SessionID(id), SessionIndex: 1, State: Completed,
			Request: Request{Workspace: workspace, SourceRunID: source}}
		if source != "" {
			run.Request.SourceSequence = 4
		}
		if goalID != "" {
			run.Request.Goal = &GoalReference{ID: goalID}
		}
		e.runs[id] = &activeRun{journal: aarJournal(t, run,
			Event{Kind: "message", Message: &provider.Message{Role: provider.User, Content: "Original task words."}},
			Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "First generated result."}},
			Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: "Second generated result."}})}
	}
	add("R1", "", "")
	add("R2", "R1", "goal")
	add("cycle", "", "goal")
	add("clean", "", "")
	e.goals["clean-goal"] = &goalJournal{goal: Goal{ID: "clean-goal", Spec: GoalSpec{Template: Request{Workspace: workspace}}}}
	add("clean-cycle-a", "", "clean-goal")
	add("clean-cycle-b", "", "clean-goal")
	_, err = store.ApplyControl(t.Context(), memory.ControlRecord{Version: 1,
		Change:      memory.ControlChange{ControlKey: memory.ControlKey{Workspace: workspace, SessionID: "R1"}, RequestID: "excluded", Mode: memory.MemoryOn},
		MemoryScope: "workspace", Cutoffs: []memory.SourceCutoff{{RunID: "R1", Through: 4}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	walk := e.memoryLineageLocked().walk(ctx, e.Memory)
	for _, item := range []struct {
		id       RunID
		sequence uint64
		want     string
	}{
		{"clean", 3, "eligible"}, {"R2", 3, "unknown"}, {"R2", 4, "unknown"},
		{"cycle", 3, "unknown"}, {"clean", 4, "eligible"}, {"cycle", 4, "unknown"},
		{"R2", 3, "unknown"},
		{"clean-cycle-a", 3, "eligible"}, {"clean-cycle-b", 4, "eligible"},
	} {
		source := memory.Source{RunID: string(item.id), Sequence: item.sequence}
		facts, err := e.sourceFactsLocked(ctx, source)
		if err != nil {
			t.Fatal(err)
		}
		status, _, err := walk.memorySourcePolicyLocked(source, facts)
		if err != nil || status != item.want {
			t.Fatalf("%s/%d: got %s, want %s: %v", item.id, item.sequence, status, item.want, err)
		}
	}
	result, err := e.MemorySourceEligibility(ctx, MemoryEligibilityRequest{Workspace: workspace,
		MemoryExtraction: MemoryExtraction{SessionID: "R2", Sources: []MemoryEventReference{{RunID: "R2", Sequence: 3}, {RunID: "R2", Sequence: 4}}}})
	if err != nil || len(result.Sources) != 2 || result.Sources[0].Status != "unknown" || result.Sources[1].Status != "unknown" {
		t.Fatalf("repeated generated sources escaped the same preflight batch: %+v %v", result, err)
	}
}

func TestApplicabilityAncestryUsesEveryExistingEdgeAndRejectsUnknownHistory(t *testing.T) {
	for _, edge := range []string{"session", "fork", "parent", "source", "review", "goal-source", "goal-owned", "missing", "import", "cycle"} {
		t.Run(edge, func(t *testing.T) {
			f := newApplicabilityFixture(t)
			workspace := t.TempDir()
			prior := f.source(t, "prior", workspace, "Earlier context.")
			current := f.source(t, "current", workspace, "Fresh direct owner input.")
			j := f.e.runs["current"].journal
			switch edge {
			case "session":
				j.run.SessionID, j.run.SessionIndex = "prior", 2
			case "fork":
				j.run.Request.Fork = &ForkReference{RunID: "prior", Sequence: 2}
			case "parent":
				j.run.ParentRunID, j.run.RootRunID = "prior", "prior"
			case "source":
				j.run.Request.SourceRunID = "prior"
			case "review":
				j.run.Request.ReviewReference = &ReviewReference{RunID: "prior"}
			case "goal-source", "goal-owned", "cycle":
				g := &goalJournal{goal: Goal{ID: "goal", Spec: GoalSpec{Template: Request{Workspace: workspace}}}}
				f.e.goals["goal"] = g
				j.run.Request.Goal = &GoalReference{ID: "goal"}
				if edge == "goal-source" {
					g.goal.Spec.SourceRuns = []RunID{"prior"}
				} else {
					f.e.runs["prior"].journal.run.Request.Goal = &GoalReference{ID: "goal"}
				}
				f.source(t, "reflection", workspace, "Private reflection.")
				f.e.runs["reflection"].journal.run.Request.Goal = &GoalReference{ID: "goal", Purpose: memoryReflectionPurpose}
			case "missing":
				j.run.Request.SourceRunID = "missing"
			case "import":
				j.run.Request.Import = &SessionImport{}
			}
			basis := memory.ApplicabilityBasis{Sources: []memory.ApplicabilitySource{{RunID: current.RunID, Sequence: current.Sequence}}}
			ancestry, err := f.e.memoryLineageLocked().applicabilityAncestryLocked(t.Context(), basis)
			if edge == "missing" || edge == "import" {
				if err == nil {
					t.Fatal("unknown ancestry was treated as independent")
				}
				return
			}
			if err != nil || !ancestry[memoryLineageNode{run: "prior"}] || !ancestry[memoryLineageNode{run: "current"}] || ancestry[memoryLineageNode{run: "reflection"}] {
				t.Fatalf("edge %s lost prior context or included reflection: %+v %v", edge, ancestry, err)
			}
			if edge == "fork" {
				_, edges, err := f.e.memoryLineageLocked().memoryLineageEdgesLocked(memoryLineageNode{run: "current"})
				if err != nil || len(edges) != 1 || edges[0].through != prior.Sequence {
					t.Fatalf("fork cut was replaced: %+v %v", edges, err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := f.e.memoryLineageLocked().applicabilityAncestryLocked(ctx, basis); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation lost: %v", err)
			}
		})
	}
}

func TestApplicabilityIndependenceIsSeparateFromAncestorLearningMode(t *testing.T) {
	f := newApplicabilityFixture(t)
	a, b := f.pair(t)
	for _, entry := range []memory.Entry{a, b} {
		id := "older-" + entry.Metadata.Sources[0].RunID
		f.source(t, id, entry.Workspace, "An older excluded context.")
		f.e.runs[RunID(entry.Metadata.Sources[0].RunID)].journal.run.Request.SourceRunID = RunID(id)
		if _, err := f.e.ChangeMemoryControl(t.Context(), memory.ControlChange{ControlKey: memory.ControlKey{Workspace: entry.Workspace, SessionID: id}, RequestID: "off", Mode: memory.MemoryOff}, MemoryControlAccess{Workspace: true}); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.list(t, ""); len(got) != 1 {
		t.Fatalf("fresh independent direct input inherited an old mode restriction: %+v", got)
	}
	f.e.runs["bravo"].journal.run.Request.SourceRunID = "older-alpha"
	if got := f.list(t, ""); len(got) != 0 {
		t.Fatalf("shared ancestor counted as independent: %+v", got)
	}
}

func TestApplicabilityProjectRootsAndExactFamilyBytes(t *testing.T) {
	for _, relationship := range []string{"same", "nested", "alias", "missing", "same-project", "same-source", "different-bytes", "different-side"} {
		t.Run(relationship, func(t *testing.T) {
			f := newApplicabilityFixture(t)
			left, right := t.TempDir(), t.TempDir()
			switch relationship {
			case "same":
				right = left
			case "nested":
				right = filepath.Join(left, "nested")
				if err := os.Mkdir(right, 0700); err != nil {
					t.Fatal(err)
				}
			case "alias":
				right = filepath.Join(right, "alias")
				if err := os.Symlink(left, right); err != nil {
					t.Fatal(err)
				}
			}
			a := f.note(t, "alpha", left, "lesson", "Inspect the evidence before changing code.")
			b := f.note(t, "bravo", right, "lesson", a.Content)
			if relationship == "different-bytes" {
				b = f.revise(t, b, "different", func(c *memory.Change) { c.Content += " " })
			}
			if relationship == "different-side" {
				b = f.revise(t, b, "different", func(c *memory.Change) { c.Metadata.Side = "sustain" })
			}
			if relationship == "missing" {
				if err := os.Remove(right); err != nil {
					t.Fatal(err)
				}
			}
			if relationship == "same-project" || relationship == "same-source" {
				x, _, err := f.e.applicabilityEvidenceLocked().applicabilityBasisLocked(t.Context(), a, "two_projects", nil)
				if err != nil {
					t.Fatal(err)
				}
				y, _, err := f.e.applicabilityEvidenceLocked().applicabilityBasisLocked(t.Context(), b, "two_projects", nil)
				if err != nil {
					t.Fatal(err)
				}
				if relationship == "same-project" {
					y.Project = x.Project
				} else {
					y.Sources[0].SHA256 = x.Sources[0].SHA256
				}
				if f.e.memoryLineageLocked().independentApplicabilityBasisLocked(t.Context(), x, y) {
					t.Fatal("copied identity or source counted twice")
				}
				return
			}
			if items := f.list(t, ""); len(items) != 0 {
				t.Fatalf("non-independent or different bytes became a candidate: %+v", items)
			}
		})
	}
}
