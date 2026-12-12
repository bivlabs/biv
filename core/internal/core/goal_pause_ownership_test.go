package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGoalPauseCancelsOwnedWorkBeforeRunsSettle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	type attempt struct {
		id  core.RunID
		ctx context.Context
	}
	entered := make(chan attempt, 3)
	release := make(chan struct{})
	settle := sync.OnceFunc(func() { close(release) })
	adapter := backend{func(call context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "hold-after-submit" && len(in.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "spawn", Name: "task_spawn",
				Arguments: json.RawMessage(`{"request_id":"child","prompt":"child","mode":"work","allow_write":true,"allow_exec":true,"max_turns":1,"timeout_seconds":60}`)}}}, nil
		}
		entered <- attempt{core.RunID(in.RunID), call}
		select {
		case <-release:
			return provider.Turn{Text: "done"}, call.Err()
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Control: goalFixtureAuthority(t),
		PolicyRaceExitDelay: new(time.Duration), Credentials: credentials{}, ModelConcurrency: core.ModelConcurrency{PerWorkspace: 3},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	defer settle()
	input := request(t)
	input.Prompt, input.Mode = "hold-after-submit", "plan"
	input.MaxTasks, input.TaskTurns, input.Timeout = 1, 1, 60
	spec := goalSpec(t, engine, input)
	spec.Grants.Write, spec.Grants.Exec = true, true
	admitted, err := engine.CreateGoal(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(t.TempDir(), "core.sock")); err != nil {
		t.Fatal(err)
	}
	active := changeGoal(t, engine, *admitted.Goal, "resume")
	other := input
	other.RequestID, other.Prompt = "unrelated", "unrelated"
	unrelated, err := engine.Submit(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	calls := make(map[core.RunID]context.Context)
	for len(calls) < 3 {
		select {
		case call := <-entered:
			calls[call.id] = call.ctx
		case <-ctx.Done():
			t.Fatalf("read-only primary, writing child and unrelated run did not enter: %+v", engine.List())
		}
	}
	var child core.Run
	for _, run := range engine.List() {
		if run.ParentRunID != "" {
			child = run
		}
	}
	if child.Request.Goal == nil || child.Request.Goal.ID != active.ID || !child.Request.AllowWrite {
		t.Fatalf("missing goal-owned writer: %+v", child)
	}
	process := processes.Start{RequestID: "kept", Argv: []string{"/bin/cat"}, Timeout: 60, Keep: true}
	started, err := engine.StartProcess(ctx, child.ID, process)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.ChangeGoal(ctx, active.ID, core.GoalChange{Action: "pause", RequestID: "stale",
		ExpectedControl: admitted.Goal.ControlRevision}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("stale pause was not rejected: %v", err)
	}
	for id, call := range calls {
		if call.Err() != nil {
			t.Fatalf("stale pause cancelled %s: %v", id, call.Err())
		}
	}
	changeGoal(t, engine, active, "pause")
	for _, id := range []core.RunID{child.ID, child.ParentRunID} {
		if !errors.Is(calls[id].Err(), context.Canceled) {
			t.Fatalf("pause did not cancel owned run %s", id)
		}
	}
	process.RequestID = "after-pause"
	if _, err := engine.StartProcess(ctx, child.ID, process); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("paused goal did not reject the new effect at the engine gate: %v", err)
	}
	for {
		record, changed, err := engine.Processes.Status(started.ID)
		if err != nil {
			t.Fatal(err)
		}
		if record.State != processes.Running {
			if record.State != processes.Cancelled {
				t.Fatalf("owned process ended without a cancellation receipt: %+v", record)
			}
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("owned process survived pause")
		}
	}
	settle()
	for _, id := range []core.RunID{child.ID, child.ParentRunID} {
		if run := completed(t, engine, id); run.State != core.Cancelled {
			t.Fatalf("owned run did not settle as cancelled: %+v", run)
		}
	}
	if run := completed(t, engine, unrelated.ID); run.State != core.Completed {
		t.Fatalf("goal control interrupted unrelated work in the same workspace: %+v", run)
	}
}
