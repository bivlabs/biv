package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

var startKeptAndPlain = provider.Turn{ToolCalls: []provider.ToolCall{
	{ID: "kept", Name: "process_start", Arguments: json.RawMessage(`{"request_id":"kept","argv":["/bin/cat"],"timeout_seconds":30,"keep":true}`)},
	{ID: "plain", Name: "process_start", Arguments: json.RawMessage(`{"request_id":"plain","argv":["/bin/cat"],"timeout_seconds":30}`)},
}}

func runProcesses(t *testing.T, engine *core.Engine, id core.RunID) map[string]bool {
	t.Helper()
	live := make(map[string]bool)
	for _, record := range engine.Processes.List() {
		if record.Owner.RunID != string(id) {
			continue
		}
		_, err := engine.Processes.Write(t.Context(), record.ID, processes.Input{RequestID: "probe", Data: []byte("x")})
		if err != nil && !errors.Is(err, processes.ErrConflict) {
			t.Fatal(err)
		}
		live[record.Request.RequestID] = err == nil
	}
	if len(live) != 2 {
		t.Fatalf("run %s started %d processes, want 2", id, len(live))
	}
	return live
}

func lifetimeEngine(t *testing.T, complete func(context.Context, provider.Input) (provider.Turn, error)) *core.Engine {
	t.Helper()
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{complete}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return engine
}

func TestRunEndKeepsOrStopsProcessesByWhoOwnsTheRun(t *testing.T) {
	for _, tc := range []struct {
		name    string
		oneShot bool
		want    map[string]bool
	}{
		{"interactive session", false, map[string]bool{"kept": true, "plain": true}},
		{"one-shot client", true, map[string]bool{"kept": true, "plain": false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			engine := lifetimeEngine(t, func(context.Context, provider.Input) (provider.Turn, error) {
				if calls.Add(1) == 1 {
					return startKeptAndPlain, nil
				}
				return provider.Turn{Text: "done"}, nil
			})
			input := request(t)
			input.AllowExec, input.EndProcessesWithRun = true, tc.oneShot
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatal(final)
			}
			if got := runProcesses(t, engine, run.ID); got["kept"] != tc.want["kept"] || got["plain"] != tc.want["plain"] {
				t.Fatalf("live processes after a normal end: %v, want %v", got, tc.want)
			}
		})
	}
}

func TestADelegatedChildStopsItsProcessesWithoutKeepWhenItEnds(t *testing.T) {
	engine := lifetimeEngine(t, func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "child" {
			if len(in.Messages) == 1 {
				return startKeptAndPlain, nil
			}
			return provider.Turn{Text: "Child result"}, nil
		}
		if len(in.Messages) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "delegate", Name: "task_spawn",
				Arguments: json.RawMessage(`{"request_id":"child","prompt":"child","mode":"work","allow_write":false,"allow_exec":true,"allow_delegate":false,"max_turns":2,"max_tokens":64,"timeout_seconds":10}`)}}}, nil
		}
		return provider.Turn{Text: "Root result"}, nil
	})
	input := request(t)
	input.AllowExec, input.MaxTurns, input.MaxTasks, input.TaskTurns = true, 4, 1, 2
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, parent.ID); final.State != core.Completed {
		t.Fatal(final)
	}
	var child core.RunID
	for _, run := range engine.List() {
		if run.ParentRunID == parent.ID {
			child = run.ID
		}
	}
	if final := completed(t, engine, child); final.State != core.Completed {
		t.Fatal(final)
	}
	if got := runProcesses(t, engine, child); !got["kept"] || got["plain"] {
		t.Fatalf("child's live processes after its normal end: %v", got)
	}
}

func TestAGoalRunStopsItsProcessesWithoutKeepWhenItEnds(t *testing.T) {
	var calls atomic.Int32
	engine := goalFixtureEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			return startKeptAndPlain, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.Prompt, input.AllowExec, input.Timeout = "hold-after-submit", true, 600
	admitted, err := engine.CreateGoal(t.Context(), goalSpec(t, engine, input))
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(t.TempDir(), "core.sock")); err != nil {
		t.Fatal(err)
	}
	changeGoal(t, engine, *admitted.Goal, "resume")
	running := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.Operation != nil && g.Operation.RunID != "" })
	if final := completed(t, engine, running.Operation.RunID); final.State != core.Completed {
		t.Fatal(final)
	}
	if got := runProcesses(t, engine, running.Operation.RunID); !got["kept"] || got["plain"] {
		t.Fatalf("goal run's live processes after its normal end: %v", got)
	}
}

func TestFailureAndCancellationStopKeptProcessesToo(t *testing.T) {
	for _, ending := range []string{"failure", "cancel"} {
		t.Run(ending, func(t *testing.T) {
			var calls atomic.Int32
			waiting := make(chan struct{})
			engine := lifetimeEngine(t, func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
				if calls.Add(1) == 1 {
					return startKeptAndPlain, nil
				}
				if ending == "failure" {
					return provider.Turn{}, errors.New("fixture model failure")
				}
				close(waiting)
				<-ctx.Done()
				return provider.Turn{}, ctx.Err()
			})
			input := request(t)
			input.AllowExec = true
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			want := core.Failed
			if ending == "cancel" {
				<-waiting
				if err := engine.Cancel(run.ID); err != nil {
					t.Fatal(err)
				}
				want = core.Cancelled
			}
			if final := completed(t, engine, run.ID); final.State != want {
				t.Fatal(final)
			}
			if got := runProcesses(t, engine, run.ID); got["kept"] || got["plain"] {
				t.Fatalf("live processes after %s: %v", ending, got)
			}
		})
	}
}
