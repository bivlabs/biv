package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/policy"
	"github.com/bivlabs/biv/core/internal/provider"
)

func goalSpec(t *testing.T, engine *core.Engine, input core.Request) core.GoalSpec {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := engine.Policies.Install(executable)
	if err != nil {
		t.Fatal(err)
	}
	record, err := engine.Intents.Apply(t.Context(), intents.Change{ID: "goal-intent", RequestID: "intake",
		Workspace: input.Workspace, Document: json.RawMessage(`{"version":1,"original":{"text":"Check the fixture"},"caller":{"kind":"agent","id":"fixture"},"definition":{"objective":"Check the fixture","scope":[],"exclusions":[],"constraints":[],"criteria":[{"id":"checked","text":"The command passes"}]},"native":9007199254740993}`)})
	if err != nil {
		t.Fatal(err)
	}
	pin := record.Reference()
	input.Intent, input.Auth = &pin, provider.OAuth
	return core.GoalSpec{RequestID: "create", Template: input,
		Policy: policy.Selection{SHA256: artifact.SHA256, Args: []string{"-test.run=^TestGoalPolicyProcess$", "--", "goal-policy-fixture"}},
		Limits: core.GoalLimits{Runs: 4, ModelCalls: 8, Repairs: 1, Decisions: 8, Deadline: time.Now().UTC().Add(time.Minute)},
		Grants: core.GoalGrants{Write: input.AllowWrite, Exec: input.AllowExec}}
}

func waitGoal(t *testing.T, engine *core.Engine, id string, condition func(core.Goal) bool) core.Goal {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for {
		_, changed, err := engine.GoalEvents(ctx, id, 0)
		if err != nil {
			t.Fatal(err)
		}
		goal, err := engine.Goal(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if condition(goal) {
			return goal
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("goal did not reach expected state: %+v", goal)
		}
	}
}

func changeGoal(t *testing.T, engine *core.Engine, goal core.Goal, action string) core.Goal {
	t.Helper()
	receipt, err := engine.ChangeGoal(t.Context(), goal.ID, core.GoalChange{
		RequestID: fmt.Sprintf("%s-%d", action, goal.ControlRevision), ExpectedControl: goal.ControlRevision, Action: action})
	if err != nil {
		t.Fatal(err)
	}
	return *receipt.Goal
}

func TestGoalPauseAndStopSurviveProgressAndRestart(t *testing.T) {
	for _, action := range []string{"pause", "stop"} {
		t.Run(action, func(t *testing.T) {
			started := make(chan context.Context, 1)
			var calls atomic.Int32
			adapter := backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
				calls.Add(1)
				started <- ctx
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
			input.Prompt = "hold-after-submit"
			spec := goalSpec(t, engine, input)
			admitted, err := engine.CreateGoal(t.Context(), spec)
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
				t.Fatal(err)
			}
			goal := changeGoal(t, engine, *admitted.Goal, "resume")
			var running context.Context
			select {
			case running = <-started:
			case <-time.After(10 * time.Second):
				t.Fatal("policy did not reach the provider")
			}
			goal = changeGoal(t, engine, goal, action)
			if !errors.Is(running.Err(), context.Canceled) {
				t.Fatalf("%s acknowledged without cancelling the primary: %v", action, running.Err())
			}
			goal = waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.LastResult != nil })
			expected := core.GoalPaused
			if action == "stop" {
				expected = core.GoalStopped
			}
			if goal.State != expected || goal.LastResult.Outcome != string(core.Cancelled) ||
				goal.Usage.Runs != 1 || goal.Usage.ModelCalls != 1 {
				t.Fatalf("progress overrode control or lost spending: %+v", goal)
			}
			if err := engine.Close(); err != nil {
				t.Fatal(err)
			}
			engine = nil
			engine, err = newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			restored, err := engine.Goal(t.Context(), goal.ID)
			if err != nil || restored.State != expected || restored.Usage != goal.Usage {
				t.Fatalf("restart changed control or spent budget: %+v %v", restored, err)
			}
			if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
				t.Fatal(err)
			}
			changeGoal(t, engine, restored, "resume")
			held := waitGoal(t, engine, goal.ID, func(g core.Goal) bool {
				return g.State == core.GoalHeld && g.Operation == nil
			})
			if calls.Load() != 1 || held.LastResult.Kind != "hold" || held.Usage.Runs != 1 {
				t.Fatalf("resume repeated the submitted run: %+v calls=%d", held, calls.Load())
			}
		})
	}
}

func TestGoalModelBudgetStopsBeforeAnotherProviderCall(t *testing.T) {
	var calls atomic.Int32
	adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) {
		calls.Add(1)
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file",
			Arguments: json.RawMessage(`{"path":"absent.txt"}`)}}}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input := request(t)
	input.Prompt = "hold-after-submit"
	spec := goalSpec(t, engine, input)
	spec.Limits.ModelCalls = 1
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(t.TempDir(), "core.sock")); err != nil {
		t.Fatal(err)
	}
	changeGoal(t, engine, *admitted.Goal, "resume")
	final := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.State == core.GoalHeld })
	runs := engine.List()
	if calls.Load() != 1 || len(runs) != 1 || runs[0].State != core.Failed ||
		final.Usage.ModelCalls != 1 || final.Usage.Runs != 1 {
		t.Fatalf("aggregate budget failed: calls=%d goal=%+v runs=%+v", calls.Load(), final, runs)
	}
	if runs[0].Failure == nil || runs[0].Failure.Category != "goal_budget" {
		t.Fatalf("goal budget is not classified on the run: %+v", runs[0].Failure)
	}
	manual := spec.Template
	manual.Goal = &core.GoalReference{ID: final.ID, OperationID: "forged"}
	if _, err := engine.Submit(t.Context(), manual); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("public submission forged goal lineage: %v", err)
	}
}
