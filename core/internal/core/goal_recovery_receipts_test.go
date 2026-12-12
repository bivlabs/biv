package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

func copyGoalCrashPrefix(t *testing.T, original completedGoalArtifacts, kind string) string {
	t.Helper()
	directory := t.TempDir()
	for _, name := range []string{"runs", "goals"} {
		if err := os.Mkdir(filepath.Join(directory, name), 0700); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(filepath.Join(original.Directory, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			data, err := os.ReadFile(filepath.Join(original.Directory, name, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(directory, name, entry.Name()), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	storagecheck.OK(t, storagecheck.ProfileDB(t, original.Directory).Checkpoint(t.Context()))
	for _, name := range []string{"intents.jsonl", "state.sqlite"} {
		data, err := os.ReadFile(filepath.Join(original.Directory, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(directory, "goals", original.Goal.ID+".jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	var prefix bytes.Buffer
	found := false
	for {
		var event core.GoalEvent
		if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(&prefix).Encode(event); err != nil {
			t.Fatal(err)
		}
		if event.Goal != nil && event.Goal.Operation != nil && event.Goal.Operation.Kind == kind {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("missing actual frozen %s operation", kind)
	}
	if err := os.WriteFile(path, prefix.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return directory
}

func TestStoppedGoalRecoversCommittedMemoryWithoutResumingWrites(t *testing.T) {
	original := goalCompletionScenario(t, "memory-partial")
	directory := copyGoalCrashPrefix(t, original, "remember")
	engine, err := newTestEngine(t, t.Context(), core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	}()
	goal, err := engine.Goal(t.Context(), original.Goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	stopped := changeGoal(t, engine, goal, "stop")
	goal, err = engine.Goal(t.Context(), stopped.ID)
	if err != nil {
		t.Fatal(err)
	}
	if goal.State != core.GoalStopped || goal.Memory == nil || len(goal.Memory.Items) != 3 ||
		goal.Memory.Items[0].State != "applied" || goal.Memory.Items[0].Revision != original.Goal.Memory.Items[0].Revision ||
		goal.Memory.Items[1].State != "not_attempted" || goal.Memory.Items[2].State != "not_attempted" {
		t.Fatalf("stopped inspection hid a committed write or resumed the batch: %+v", goal.Memory)
	}
	history, err := engine.Memory.History(memory.Key{Scope: "workspace", Workspace: goal.Spec.Template.Workspace, ID: "fixture-memory"})
	if err != nil || len(history) != 1 {
		t.Fatalf("receipt recovery duplicated a memory write: %+v %v", history, err)
	}
	if _, err := engine.Memory.Get(memory.Key{Scope: "workspace", Workspace: goal.Spec.Template.Workspace, ID: "not-attempted"}); !errors.Is(err, memory.ErrNotFound) {
		t.Fatalf("recovery executed an uncommitted item: %v", err)
	}
	changeGoal(t, engine, goal, "resume")
	if err := engine.StartGoals(filepath.Join(directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	final := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalComplete })
	if final.Memory.State != "partial" || final.Memory.Items[1].State != "conflict" ||
		final.Memory.Items[0].Revision != original.Goal.Memory.Items[0].Revision {
		t.Fatalf("explicit resume failed to consume the same frozen batch: %+v", final.Memory)
	}
}

func TestAARRecoveryRestoresTextCountsAndCommittedSelfLesson(t *testing.T) {
	for _, scenario := range []string{"memory-aar", "memory-aar-invalid"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			original := goalCompletionScenario(t, scenario)
			directory := copyGoalCrashPrefix(t, original, "remember")
			engine, err := newTestEngine(t, t.Context(), core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: directory})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			goal, err := engine.Goal(t.Context(), original.Goal.ID)
			if err != nil {
				t.Fatal(err)
			}
			count := len(original.Goal.Memory.Items)
			if goal.Memory == nil || !reflect.DeepEqual(goal.Memory.AAR, original.Goal.Memory.AAR) ||
				!reflect.DeepEqual(goal.Memory.AARError, original.Goal.Memory.AARError) || goal.Memory.State != "applied" ||
				goal.Memory.Counts == nil || goal.Memory.Counts.Self == nil || goal.Memory.Counts.Self.Sustain != 1 ||
				len(goal.Memory.Items) != count || goal.Memory.Items[0].Status != "held" || goal.Memory.Items[0].Self == nil {
				t.Fatalf("AAR crash recovery lost committed data: %+v", goal.Memory)
			}
			history, err := engine.Memory.History(memory.Key{Scope: "workspace", Workspace: goal.Spec.Template.Workspace, ID: "lesson-evidence"})
			if err != nil || len(history) != 1 {
				t.Fatalf("recovery duplicated writes: %v %v", history, err)
			}
			if scenario == "memory-aar-invalid" {
				facts, err := engine.Memory.History(memory.Key{Scope: "workspace", Workspace: goal.Spec.Template.Workspace, ID: "fact-evidence"})
				if err != nil || len(facts) != 1 || goal.Memory.Items[1].Status != "adopted" ||
					goal.Memory.Items[1].Revision != original.Goal.Memory.Items[1].Revision {
					t.Fatalf("recovery lost or repeated the adopted fact: %+v %v", facts, err)
				}
			}
			stopped := changeGoal(t, engine, goal, "stop")
			if !reflect.DeepEqual(stopped.Memory.AAR, original.Goal.Memory.AAR) ||
				!reflect.DeepEqual(stopped.Memory.AARError, original.Goal.Memory.AARError) || stopped.Memory.Counts.Self.Sustain != 1 {
				t.Fatal("stop erased AAR result")
			}
		})
	}
}

func TestFrozenReflectionRechecksRevokedMemoryGrantBeforeRunAdmission(t *testing.T) {
	original := goalCompletionScenario(t, "memory-apply")
	directory := copyGoalCrashPrefix(t, original, "reflect")
	if err := os.Remove(filepath.Join(directory, "runs", string(original.Goal.Memory.ReflectionRunID)+".jsonl")); err != nil {
		t.Fatal(err)
	}
	calls := make(chan struct{}, 1)
	engine, err := newTestEngine(t, t.Context(), core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			calls <- struct{}{}
			return provider.Turn{Text: `{"version":1,"changes":[]}`}, nil
		}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	}()
	goal, err := engine.Goal(t.Context(), original.Goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	grants := goal.Grants
	grants.MemoryWrite = false
	if _, err := engine.ChangeGoal(t.Context(), goal.ID, core.GoalChange{
		RequestID: "revoke-memory", ExpectedControl: goal.ControlRevision, Action: "grants", Grants: &grants,
	}); err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	final := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalComplete })
	select {
	case <-calls:
		t.Fatal("revoked reflection still invoked the provider")
	default:
	}
	if final.Usage.Runs != goal.Usage.Runs || final.Usage.ModelCalls != goal.Usage.ModelCalls ||
		final.Memory == nil || final.Memory.State != "failed" {
		t.Fatalf("revoked reflection spent budget or lost its rejection: %+v", final)
	}
}

func TestAARRechecksSlotLimitsAfterFrozenOperationRestart(t *testing.T) {
	original := goalCompletionScenario(t, "memory-aar")
	directory := copyGoalCrashPrefix(t, original, "reflect")
	if err := os.Remove(filepath.Join(directory, "runs", string(original.Goal.Memory.ReflectionRunID)+".jsonl")); err != nil {
		t.Fatal(err)
	}
	calls := make(chan struct{}, 1)
	engine, err := newTestEngine(t, t.Context(), core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: directory, Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			calls <- struct{}{}
			return provider.Turn{Text: `{"version":2,"changes":[]}`}, nil
		}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "review",
		Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"}, SwitchAt: 20, StopAt: 3}}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", ObservedAt: time.Now(), Source: "query",
		Windows: []quota.Window{{Name: "five_hour", UsedPercent: 99}}}); err != nil {
		t.Fatal(err)
	}
	before, err := engine.Goal(t.Context(), original.Goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	final := waitGoal(t, engine, before.ID, func(g core.Goal) bool { return g.State == core.GoalComplete })
	select {
	case <-calls:
		t.Fatal("a frozen reflection ignored the new plan limit")
	default:
	}
	if final.Memory == nil || final.Memory.State != "skipped" || final.Memory.Reason != "limit" || final.Usage.Runs != before.Usage.Runs {
		t.Fatalf("restarted reflection did not skip without spending a run: %+v", final.Memory)
	}
	events, _, err := engine.GoalEvents(t.Context(), final.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range events {
		if event.Kind == "operation_result" && event.Goal != nil && event.Goal.LastResult != nil && event.Goal.LastResult.Kind == "reflect" && event.Goal.LastResult.Outcome == "skipped" {
			found = true
			if event.Goal.State != core.GoalActive || event.Goal.Memory.State != "skipped" || event.Goal.Memory.Reason != "limit" {
				t.Fatal("the active goal lost its skip record")
			}
		}
	}
	if !found {
		t.Fatal("skip outcome was not journaled")
	}
}

func TestPausedAcceptanceGapCanResumePastDeadlineWithoutNewWork(t *testing.T) {
	original := goalCompletionScenario(t, "decision-budget")
	directory := copyGoalCrashPrefix(t, original, "accept")
	engine, err := newTestEngine(t, t.Context(), core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	}()
	goal, err := engine.Goal(t.Context(), original.Goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	goal = changeGoal(t, engine, goal, "pause")
	limits := goal.Limits
	limits.Deadline = time.Now().UTC().Add(20 * time.Millisecond)
	receipt, err := engine.ChangeGoal(t.Context(), goal.ID, core.GoalChange{RequestID: "expire", ExpectedControl: goal.ControlRevision, Action: "budget", Limits: &limits})
	if err != nil {
		t.Fatal(err)
	}
	goal = *receipt.Goal
	timer := time.NewTimer(time.Until(limits.Deadline))
	defer timer.Stop()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-timer.C:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	receipt, err = engine.ChangeGoal(t.Context(), goal.ID, core.GoalChange{RequestID: "resume-expired", ExpectedControl: goal.ControlRevision, Action: "resume"})
	if err != nil {
		t.Fatalf("persisted acceptance required new budget: %v", err)
	}
	if err := engine.StartGoals(filepath.Join(directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	final := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalComplete })
	if final.Usage != receipt.Goal.Usage || final.Completion == nil || final.Limits.Deadline != limits.Deadline {
		t.Fatalf("completion spent or extended budget: %+v", final)
	}
}
