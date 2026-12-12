package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestARestartedLeadWithAnInterruptedWritingChildStillHolds(t *testing.T) {
	childStarted := make(chan struct{})
	adapter := backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
		if input.Messages[0].Content == "child" {
			close(childStarted)
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		if len(input.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "delegate", Name: "task_spawn",
				Arguments: json.RawMessage(`{"request_id":"child","prompt":"child","mode":"work","allow_write":true,"allow_exec":false,"allow_delegate":false,"max_turns":1,"max_tokens":0,"timeout_seconds":60}`)}}}, nil
		}
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}}
	config := core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if engine != nil {
			if err := engine.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	input := request(t)
	input.Prompt, input.Mode, input.Timeout, input.MaxTasks, input.TaskTurns = "lead-hold", "plan", 600, 1, 1
	input.AllowWrite, input.AllowExec = false, false
	spec := goalSpec(t, engine, input)
	spec.Grants.Write = true
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(config.Directory, "core.sock")
	if err := engine.StartGoals(socket); err != nil {
		t.Fatal(err)
	}
	changeGoal(t, engine, *admitted.Goal, "resume")
	select {
	case <-childStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("the writing child did not reach the provider")
	}
	prefixes := map[core.RunID][]byte{}
	var lead core.RunID
	for _, run := range engine.List() {
		_, events, _, err := engine.Snapshot(run.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		var committed bytes.Buffer
		for _, event := range events {
			if err := json.NewEncoder(&committed).Encode(event); err != nil {
				t.Fatal(err)
			}
		}
		prefixes[run.ID] = committed.Bytes()
		if run.ParentRunID == "" {
			lead = run.ID
		}
	}
	if len(prefixes) != 2 || lead == "" {
		t.Fatalf("expected the lead and its writing child, got %d runs", len(prefixes))
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	for id, data := range prefixes {
		if err := os.WriteFile(filepath.Join(config.Directory, "runs", string(id)+".jsonl"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(socket); err != nil {
		t.Fatal(err)
	}
	held := waitGoal(t, engine, admitted.GoalID, holdSettled)
	if held.UncertainRun != lead {
		t.Fatalf("a lead with an interrupted writing child went on without reconciliation: %+v", held)
	}
}

func holdSettled(g core.Goal) bool {
	return g.State == core.GoalHeld && (g.UncertainRun != "" || g.Operation == nil)
}

func TestGoalRestartHoldsInterruptedRunUntilExactReconciliation(t *testing.T) {
	for _, writes := range []bool{true, false} {
		t.Run(map[bool]string{true: "writes", false: "read-only"}[writes], func(t *testing.T) {
			started := make(chan struct{})
			var calls atomic.Int32
			adapter := backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
				calls.Add(1)
				close(started)
				<-ctx.Done()
				return provider.Turn{}, ctx.Err()
			}}
			config := core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: t.TempDir(), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
			engine, err := newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if engine != nil {
					if err := engine.Close(); err != nil {
						t.Error(err)
					}
				}
			})
			input := request(t)
			input.Prompt, input.AllowWrite = "hold-after-submit", writes
			admitted, err := engine.CreateGoal(t.Context(), goalSpec(t, engine, input))
			if err != nil {
				t.Fatal(err)
			}
			socket := filepath.Join(config.Directory, "core.sock")
			if err := engine.StartGoals(socket); err != nil {
				t.Fatal(err)
			}
			changeGoal(t, engine, *admitted.Goal, "resume")
			select {
			case <-started:
			case <-time.After(10 * time.Second):
				t.Fatal("run did not reach the provider")
			}
			pending := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool {
				return g.Operation != nil && g.Operation.RunID != ""
			})
			run, events, _, err := engine.Snapshot(pending.Operation.RunID, 0)
			if err != nil {
				t.Fatal(err)
			}
			var committed bytes.Buffer
			for _, event := range events {
				if err := json.NewEncoder(&committed).Encode(event); err != nil {
					t.Fatal(err)
				}
			}
			if err := engine.Close(); err != nil {
				t.Fatal(err)
			}
			engine = nil
			if err := os.WriteFile(filepath.Join(config.Directory, "runs", string(run.ID)+".jsonl"), committed.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			engine, err = newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.StartGoals(socket); err != nil {
				t.Fatal(err)
			}
			held := waitGoal(t, engine, pending.ID, holdSettled)
			if !writes {
				if held.UncertainRun != "" || calls.Load() != 1 || held.LastResult == nil || held.LastResult.Kind != "hold" {
					t.Fatalf("a read-only interrupted run was held for reconciliation: %+v calls=%d", held, calls.Load())
				}
				return
			}
			if held.UncertainRun != run.ID || calls.Load() != 1 || held.Usage.Runs != 1 || held.Usage.ModelCalls != 1 {
				t.Fatalf("restart replayed or lost the interrupted operation: %+v calls=%d", held, calls.Load())
			}
			change := core.GoalChange{RequestID: "reconcile", ExpectedControl: held.ControlRevision, Action: "resume"}
			if _, err := engine.ChangeGoal(t.Context(), held.ID, change); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("interrupted run resumed without exact reconciliation: %v", err)
			}
			change.ReconciledRun, change.Reason = run.ID, "Fixture operator inspected the interrupted run"
			if _, err := engine.ChangeGoal(t.Context(), held.ID, change); err != nil {
				t.Fatal(err)
			}
			final := waitGoal(t, engine, held.ID, func(g core.Goal) bool {
				return g.State == core.GoalHeld && g.Operation == nil
			})
			if final.ReconciledRun != run.ID || final.UncertainRun != "" || calls.Load() != 1 ||
				final.Usage.ModelCalls != 1 || final.LastResult.Kind != "hold" {
				t.Fatalf("reconciliation replayed work or lost its outcome: %+v calls=%d", final, calls.Load())
			}
		})
	}
}
