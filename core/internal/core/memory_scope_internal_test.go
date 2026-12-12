package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/goals"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestGoalMemoryScopeUsesCanonicalTargetAndRecoversExactReceipts(t *testing.T) {
	for _, test := range []struct {
		name, grant   string
		typed, legacy bool
		action        string
	}{
		{"untyped local", "workspace", false, false, ""},
		{"typed local", "workspace", true, false, ""},
		{"untyped broad grant", "all", false, false, ""},
		{"typed broad grant", "all", true, false, ""},
		{"untyped user grant", "user", false, false, ""},
		{"typed user grant", "user", true, false, ""},
		{"old untyped user", "user", false, true, ""},
		{"old typed user", "user", true, true, ""},
		{"new untyped user revision", "user", false, false, "revise"},
		{"new typed user revision", "user", true, false, "revise"},
		{"untyped user retraction", "user", false, false, "retract"},
		{"typed user retraction", "user", true, false, "retract"},
	} {
		t.Run(test.name, func(t *testing.T) {
			g := goalJournalFixture(t).goal
			g.Spec.Template.MemoryScope, g.Grants.MemoryWrite, g.Spec.Grants.MemoryWrite = test.grant, true, true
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
			sourceRun := Run{ID: "source", State: Completed, Request: Request{Workspace: g.Spec.Template.Workspace, Intent: &pin, Goal: &GoalReference{ID: g.ID}}}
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
			source := memory.Source{Workspace: g.Spec.Template.Workspace, RunID: string(sourceRun.ID), Sequence: 2, SHA256: ref.SHA256}
			meta := &memory.Metadata{Kind: "observed", State: "active", Reason: "Project observation", Sources: []memory.Source{source}}
			proposal := memory.ProposedChange{Key: memory.Key{Scope: "user", ID: "lesson-project"}, Content: "The project uses concise reports.", Metadata: meta}
			typedChange := memory.ExtractionChange{Op: "add", Type: "lesson", Name: proposal.ID, Scope: "user", Kind: "observed",
				Content: proposal.Content, Reason: meta.Reason, Sources: []memory.ExtractionSource{{RunID: string(sourceRun.ID), Sequence: 2}}}
			var targets []GoalMemoryTarget
			if test.action != "" {
				original := memory.Change{Key: proposal.Key, RequestID: "existing", Content: proposal.Content, Metadata: meta.Clone()}
				origin := memory.Origin{Kind: "operator"}
				if test.typed {
					original.Metadata.V, original.Metadata.Type, original.Metadata.UID = memory.TypedVersion, "lesson", "m-"+strings.Repeat("a", 20)
					original.Metadata.Sources[0].Speaker = "agent"
					origin = memory.Origin{Kind: "memory_policy", RunID: "earlier"}
				}
				existing, err := store.Apply(t.Context(), original, origin)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(existing)
				if err != nil {
					t.Fatal(err)
				}
				targets = []GoalMemoryTarget{{Key: existing.Key, Revision: existing.Revision, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}}
				proposal.ExpectedRevision, typedChange.ExpectedRevision, typedChange.Op = existing.Revision, existing.Revision, test.action
				if test.action == "retract" {
					proposal.Retract, proposal.Content, typedChange.Content = true, "", ""
				}
			}
			var reply []byte
			if test.typed {
				reply, err = json.Marshal(map[string]any{"version": 2, "changes": []memory.ExtractionChange{typedChange}})
			} else {
				reply, err = json.Marshal(memory.Proposal{Version: 1, Changes: []memory.ProposedChange{proposal}})
			}
			if err != nil {
				t.Fatal(err)
			}
			reflectionRun := Run{ID: "reflection", State: Completed, Request: Request{Workspace: g.Spec.Template.Workspace, Mode: "plan", MaxTurns: 1, Intent: &pin,
				Goal: &GoalReference{ID: g.ID, OperationID: "reflect", Purpose: memoryReflectionPurpose}}}
			reflection := aarJournal(t, reflectionRun, Event{Kind: "message", Message: &provider.Message{Role: provider.Assistant, Content: string(reply)}})
			engine := &Engine{ctx: t.Context(), Memory: store, goals: map[string]*goalJournal{g.ID: j},
				runs: map[RunID]*activeRun{sourceRun.ID: {journal: sourceJournal}, reflectionRun.ID: {journal: reflection}}}
			g.Memory = &GoalMemoryReport{State: "proposed", ReflectionRunID: reflectionRun.ID, ReflectionOperationID: "reflect"}
			payload, err := json.Marshal(GoalReflectOperation{Request: reflectionRun.Request, Sources: []memory.Source{source}, Targets: targets})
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
			rawRef, err := goalEventReceipt(event)
			if err != nil {
				t.Fatal(err)
			}
			var reference GoalReceiptReference
			if err := json.Unmarshal(rawRef, &reference); err != nil {
				t.Fatal(err)
			}
			input := GoalRememberOperation{ReflectionRunID: reflectionRun.ID, Source: reference}
			if !test.typed {
				input.Changes = []memory.ProposedChange{proposal}
			}
			payload, err = json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			g.Operation = &GoalOperation{ID: "remember", Kind: "remember", RequestID: "remember", PolicySHA: g.Policy.SHA256, Payload: payload}
			if _, err := j.append(GoalEvent{Kind: "decision", Goal: &g}); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(j.file.Name())
			if err != nil {
				t.Fatal(err)
			}
			listedRetraction := test.typed && test.action == "retract"
			if listedRetraction {
				var fresh GoalMemoryReport
				err := rememberTypedLocked(t.Context(), engine.recovery.goalRuns(engine.runs), engine.decideMemoryLocked, memoryCopies{}, j,
					*g.Operation, input, []memory.ExtractionItem{{Change: typedChange}}, &fresh)
				if err != nil || len(fresh.Items) != 1 || fresh.Items[0].Key != proposal.Key || fresh.Items[0].State != "rejected" || fresh.Items[0].Rule != "D-M7" {
					t.Fatalf("fresh typed retraction: %+v %v", fresh, err)
				}
			}
			if test.legacy || listedRetraction {
				change := goalMemoryChange(*g.Operation, 0, proposal)
				if test.typed {
					change.RequestID = goals.Key("memory", g.Operation.ID, "0", "0")
					change.Metadata = meta.Clone()
					change.Metadata.V, change.Metadata.Type, change.Metadata.UID = memory.TypedVersion, "lesson", "m-"+strings.Repeat("b", 20)
					change.Metadata.Sources[0].Speaker = "agent"
					if listedRetraction {
						change.Metadata.UID = "m-" + strings.Repeat("a", 20)
					}
				}
				if _, err := store.Apply(t.Context(), change, goalMemoryOrigin(g, *g.Operation, reflectionRun.ID)); err != nil {
					t.Fatal(err)
				}
			}
			_, err = engine.rememberGoalLocked(j, input)
			if test.action == "revise" {
				if err != nil || j.goal.Memory.State != "failed" || len(j.goal.Memory.Items) != 1 ||
					!strings.HasPrefix(j.goal.Memory.Items[0].Error, ErrGlobalMemoryApplication.Error()) {
					t.Fatalf("goal reflection bypassed global applicability: %+v %v", j.goal.Memory, err)
				}
				records, err := store.Records()
				current, readErr := store.Get(proposal.Key)
				if err != nil || readErr != nil || len(records) != 1 || current.Revision != proposal.ExpectedRevision {
					t.Fatalf("denied user revision mutated its target: %+v %v %v", current, err, readErr)
				}
				return
			}
			if test.grant == "user" && !test.legacy && test.action == "" {
				if test.typed {
					if err != nil || j.goal.Memory.State != "failed" || len(j.goal.Memory.Items) != 1 || !strings.HasPrefix(j.goal.Memory.Items[0].Error, "scope_not_granted:") {
						t.Fatalf("typed normalized target escaped its grant: %+v %v", j.goal.Memory, err)
					}
				} else if !errors.Is(err, ErrConflict) || err.Error() != ErrConflict.Error()+": memory target was not in the admitted snapshot" {
					t.Fatalf("untyped normalized target escaped its grant: %v", err)
				}
				records, err := store.Records()
				if err != nil || len(records) != 0 {
					t.Fatalf("denied goal wrote memory: %+v %v", records, err)
				}
				return
			}
			want := memory.Key{Scope: "workspace", Workspace: g.Spec.Template.Workspace, ID: proposal.ID}
			if test.legacy || test.action != "" {
				want = proposal.Key
			}
			if err != nil || j.goal.Memory.State != "applied" || len(j.goal.Memory.Items) != 1 || j.goal.Memory.Items[0].Key != want {
				t.Fatalf("goal scope or receipt changed: %+v %v", j.goal.Memory, err)
			}
			entry, err := store.Get(want)
			if err != nil {
				t.Fatal(err)
			}
			if test.action == "retract" && !entry.Retracted {
				t.Fatal("goal could not narrow an existing user record")
			}
			path := filepath.Join(t.TempDir(), g.ID+".jsonl")
			if err := os.WriteFile(path, before, 0600); err != nil {
				t.Fatal(err)
			}
			reopened, err := openGoalJournal(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := reopened.file.Close(); err != nil {
					t.Error(err)
				}
			})
			engine.goals[g.ID] = reopened
			if err := engine.recoverGoalMemory(reopened); err != nil {
				t.Fatal(err)
			}
			report := reopened.goal.Memory
			if report.State != "applied" || len(report.Items) != 1 || report.Items[0].Key != want || report.Items[0].Revision != entry.Revision {
				t.Fatalf("restart rebound or lost the committed target: %+v", report)
			}
			records, err := store.Records()
			wantRecords := 1
			if test.action != "" {
				wantRecords = 2
			}
			if err != nil || len(records) != wantRecords {
				t.Fatalf("restart repeated a memory write: %+v %v", records, err)
			}
		})
	}
}
