package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMemoryControlFreshGoalRecoveryInheritsSourceRestriction(t *testing.T) {
	engine, config := servedGoalEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.MemoryScope = "all"
	source, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	source = completed(t, engine, source.ID)
	setMemoryMode(t, engine, source, memory.MemoryOff)
	input.RequestID, input.Prompt, input.MemoryMode = "goal-source", "source-plan", memory.MemoryOn
	spec := goalSpec(t, engine, input)
	spec.SourceRuns = []core.RunID{source.ID}
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	goal := changeGoal(t, engine, *admitted.Goal, "resume")
	goal = waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State != core.GoalActive })
	id, found := strings.CutPrefix(goal.Reason, "continued ")
	if !found {
		t.Fatalf("normal recovery was held by optional memory: %+v", goal)
	}
	recovered, _, err := engine.Status(core.RunID(id))
	if err != nil || recovered.SessionID == source.SessionID || recovered.State != core.Completed {
		t.Fatalf("recovery was not a fresh completed conversation: %+v %v", recovered, err)
	}
	state, err := engine.MemoryControl(t.Context(), memory.ControlKey{Workspace: input.Workspace, SessionID: string(recovered.SessionID)})
	if err != nil || state.Mode != memory.MemoryOff || state.MemoryScope != "all" {
		t.Fatalf("policy-selected on escaped its source restriction: %+v %v", state, err)
	}
	setMemoryMode(t, engine, recovered, memory.MemoryOn)
	old, err := engine.MemoryControl(t.Context(), memory.ControlKey{Workspace: input.Workspace, SessionID: string(source.SessionID)})
	if err != nil || old.Mode != memory.MemoryOff {
		t.Fatal("fresh recovery control aliased its source")
	}
}

func TestMemoryControlOwnerNoteRestatementUsesRevisionAndSuppressesOff(t *testing.T) {
	for _, test := range []struct {
		mode   memory.ControlMode
		legacy bool
	}{{memory.MemoryOn, false}, {memory.MemoryOff, false}, {memory.MemoryOn, true}, {memory.MemoryOff, true}} {
		t.Run(fmt.Sprintf("%s-legacy-%t", test.mode, test.legacy), func(t *testing.T) {
			mode := test.mode
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			entered, release := make(chan string, 1), make(chan struct{})
			var calls atomic.Int32
			directory := t.TempDir()
			engine, err := newTestEngine(t, ctx, core.Config{Directory: directory, Credentials: credentials{},
				PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t),
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
					if calls.Add(1) == 1 {
						entered <- input.RunID
						select {
						case <-release:
						case <-ctx.Done():
							return provider.Turn{}, ctx.Err()
						}
						return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file",
							Arguments: json.RawMessage(`{"path":"missing-fixture.txt"}`)}}}, nil
					}
					return provider.Turn{Text: "done"}, nil
				}}}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			input := request(t)
			input.Instructions, input.MemoryScope, input.MaxTurns = "gate plan_agreement", "workspace", 3
			input.MemoryGate = &core.RunMemoryGate{Point: "plan_agreement"}
			if test.legacy {
				input.Instructions, input.MemoryGate = "gate scope_check", nil
			}
			admitted, err := engine.CreateGoal(ctx, goalSpec(t, engine, input))
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.StartGoals(filepath.Join(directory, "core.sock")); err != nil {
				t.Fatal(err)
			}
			goal := changeGoal(t, engine, *admitted.Goal, "resume")
			var run core.Run
			select {
			case id := <-entered:
				run, _, err = engine.Status(core.RunID(id))
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if mode == memory.MemoryOff {
				setMemoryMode(t, engine, run, mode)
			}
			current, err := engine.Goal(ctx, goal.ID)
			if err != nil {
				t.Fatal(err)
			}
			note := "Preserve this exact owner note."
			changed, err := engine.ChangeGoal(ctx, goal.ID, core.GoalChange{RequestID: "c1-note",
				ExpectedControl: current.ControlRevision, Action: "note", Reason: note})
			if err != nil {
				t.Fatal(err)
			}
			close(release)
			waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State != core.GoalActive })
			var receipts []core.Event
			for _, event := range runEvents(t, engine, run.ID) {
				if event.Gate != nil && event.Gate.Point == "owner_note" {
					receipts = append(receipts, event)
				}
			}
			if len(receipts) != 1 || receipts[0].Gate.NoteRevision != changed.Goal.ControlRevision {
				t.Fatalf("owner-note revision was lost or duplicated: %+v", receipts)
			}
			if mode == memory.MemoryOff && (receipts[0].Message != nil || receipts[0].Gate.Suppressed != "memory_off") {
				t.Fatal("off owner-note restatement was not explicitly suppressed")
			}
			if mode == memory.MemoryOn && (receipts[0].Message == nil || receipts[0].Gate.Suppressed != "") {
				t.Fatal("on owner-note restatement was not delivered")
			}
			persisted, err := engine.Goal(ctx, goal.ID)
			if err != nil || len(persisted.Notes) != 1 || persisted.Notes[0].Text != note {
				t.Fatalf("memory control rewrote the actual owner note: %+v %v", persisted.Notes, err)
			}
		})
	}
}
