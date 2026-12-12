package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGoalRecoveryPreservesBlockedAdmissionBeforeAdvancingControl(t *testing.T) {
	f := &goalRecoveryFixture{}
	calls := []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: json.RawMessage(`{"path":"recovery-private.txt","content":"applied\n"}`)}}
	for _, id := range []string{"one", "two", "three"} {
		body, err := json.Marshal(core.TaskRequest{RequestID: id, Prompt: "child", Mode: "work",
			AllowExec: true, MaxTurns: 1, Timeout: 1})
		if err != nil {
			t.Fatal(err)
		}
		calls = append(calls, provider.ToolCall{ID: id, Name: "task_spawn", Arguments: body})
	}
	f.config = core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t),
		Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			f.calls.Add(1)
			return provider.Turn{ToolCalls: calls}, nil
		}}}}
	var err error
	f.engine, err = newTestEngine(t, t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if f.engine != nil {
			if err := f.engine.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	input := request(t)
	input.Prompt, input.AllowWrite, input.MaxTasks, input.TaskTurns = "hold-after-submit", true, 2, 2
	spec := goalSpec(t, f.engine, input)
	spec.Limits.Deadline = time.Now().Add(10 * time.Minute)
	admitted, err := f.engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	f.goal = *admitted.Goal
	if err := f.engine.StartGoals(filepath.Join(f.config.Directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	changeGoal(t, f.engine, f.goal, "resume")
	f.goal = waitGoal(t, f.engine, f.goal.ID, func(g core.Goal) bool {
		return g.State == core.GoalHeld && g.Operation == nil
	})
	if f.goal.Progress == nil || f.goal.Progress.Stop != core.GoalStopNoProgress || f.calls.Load() != 1 {
		t.Fatalf("fixture did not produce the real admission stop: %+v calls=%d", f.goal, f.calls.Load())
	}
	runs := f.engine.List()
	if len(runs) != 1 {
		t.Fatalf("refused children executed: %+v", runs)
	}
	run, events, _, err := f.engine.Snapshot(runs[0].ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var runPrefix, goalPrefix bytes.Buffer
	for _, event := range events {
		if event.Run != nil && event.Run.State != core.Running {
			break
		}
		if err := json.NewEncoder(&runPrefix).Encode(event); err != nil {
			t.Fatal(err)
		}
	}
	goals, _, err := f.engine.GoalEvents(t.Context(), f.goal.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range goals {
		if event.Result != nil && event.Result.OperationID == run.Request.Goal.OperationID {
			break
		}
		if err := json.NewEncoder(&goalPrefix).Encode(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.engine.Close(); err != nil {
		t.Fatal(err)
	}
	f.engine = nil
	for path, data := range map[string][]byte{
		filepath.Join(f.config.Directory, "runs", string(run.ID)+".jsonl"): runPrefix.Bytes(),
		filepath.Join(f.config.Directory, "goals", f.goal.ID+".jsonl"):     goalPrefix.Bytes(),
	} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	f.reopen(t, true)
	f.goal = waitGoal(t, f.engine, f.goal.ID, holdSettled)
	review := f.review(t, "blocked")
	if !slices.Contains(review.AllowedActions, "resume") {
		t.Fatalf("denied admissions were mistaken for external effects: %+v", review)
	}

	receipt, err := f.engine.ChangeGoal(t.Context(), f.goal.ID, f.resume("consume", review.ReviewID))

	if err != nil || receipt.Goal.State != core.GoalHeld || receipt.Goal.Operation != nil ||
		receipt.Goal.Progress == nil || receipt.Goal.Progress.Stop != core.GoalStopNoProgress ||
		!reflect.DeepEqual(receipt.Goal.LastResult, f.goal.LastResult) || receipt.Goal.Usage != f.goal.Usage ||
		f.calls.Load() != 1 {
		t.Fatalf("recovery bypassed the prior stop or replayed work: %+v calls=%d error=%v", receipt, f.calls.Load(), err)
	}
}
