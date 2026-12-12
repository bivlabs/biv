package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestMemoryControlSkipsOptionalReflectionWithoutHoldingActiveWork(t *testing.T) {
	var calls atomic.Int32
	engine, config := servedGoalEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		calls.Add(1)
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.Prompt, input.MemoryScope, input.MemoryMode = "c1-learning-skip", "workspace", memory.MemoryOff
	spec := goalSpec(t, engine, input)
	spec.Grants.MemoryWrite = true
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	active := changeGoal(t, engine, *admitted.Goal, "resume")
	final := waitGoal(t, engine, active.ID, func(g core.Goal) bool { return g.State != core.GoalActive })
	if final.Reason != "main work continued after memory skip" || final.Memory == nil || final.Memory.State != "skipped" ||
		final.Usage.Runs != 2 || final.Usage.ModelCalls != 2 || calls.Load() != 2 {
		t.Fatalf("optional learning held or consumed main work: state=%s reason=%s usage=%+v memory=%+v calls=%d",
			final.State, final.Reason, final.Usage, final.Memory, calls.Load())
	}
	events, _, err := engine.GoalEvents(t.Context(), final.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range events {
		if event.Result != nil && event.Result.Kind == "reflect" && event.Result.Outcome == "skipped" {
			found = true
			var decision core.GoalDecision
			if err := json.Unmarshal(event.Decision, &decision); err != nil {
				t.Fatal(err)
			}
			if event.Goal == nil || event.Goal.State != core.GoalActive || event.Goal.Operation != nil ||
				!bytes.Equal(event.Goal.Checkpoint, decision.Checkpoint) ||
				event.Goal.Usage.Runs != 1 || event.Goal.Usage.ModelCalls != 1 {
				t.Fatalf("skip did not preserve the exact policy checkpoint and budget: %+v", event.Goal)
			}
		}
	}
	if !found {
		t.Fatal("missing consumable skipped result")
	}
}

func TestMemoryControlSkipsFrozenReflectionAndPreservesAcceptedCompletion(t *testing.T) {
	original := goalCompletionScenario(t, "memory-apply")
	directory := copyGoalCrashPrefix(t, original, "reflect")
	if err := os.Remove(filepath.Join(directory, "runs", string(original.Goal.Memory.ReflectionRunID)+".jsonl")); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory, Credentials: credentials{},
		Control: goalFixtureAuthority(t), PolicyRaceExitDelay: new(time.Duration),
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			calls.Add(1)
			return provider.Turn{Text: `{"version":1,"changes":[]}`}, nil
		}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	before, err := engine.Goal(t.Context(), original.Goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	source, _, err := engine.Status(before.Completion.Finish.RunID)
	if err != nil {
		t.Fatal(err)
	}
	setMemoryMode(t, engine, source, memory.MemoryOff)
	if err := engine.StartGoals(filepath.Join(directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	final := waitGoal(t, engine, before.ID, func(g core.Goal) bool { return g.State == core.GoalComplete })
	if calls.Load() != 0 || final.Usage.Runs != before.Usage.Runs || final.Usage.ModelCalls != before.Usage.ModelCalls ||
		final.Memory == nil || final.Memory.State != "skipped" || !strings.Contains(final.Memory.Reason, "source") ||
		final.Completion.Finish != before.Completion.Finish {
		t.Fatalf("restriction spent a run or changed accepted completion: usage=%+v memory=%+v calls=%d",
			final.Usage, final.Memory, calls.Load())
	}
}
