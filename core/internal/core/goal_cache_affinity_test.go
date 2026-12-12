package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGoalCacheSharesOnlyAuthorityWithoutSharingHistory(t *testing.T) {
	captured := make(chan provider.Input, 16)
	adapter := backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
		captured <- input
		return provider.Turn{
			Text: "author-only-result",
			Native: &provider.NativeState{Provider: provider.OpenAI,
				Blocks: []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":"author-only-reasoning"}`)}},
		}, nil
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
	input.AllowWrite = true
	workspaceRules := strings.Repeat("Shared workspace evidence does not grant permissions.\n", 160)
	if err := os.WriteFile(filepath.Join(input.Workspace, "AGENTS.md"), []byte(workspaceRules), 0600); err != nil {
		t.Fatal(err)
	}
	spec := goalSpec(t, engine, input)
	spec.Policy.Args = []string{"-test.run=^TestGoalCachePolicyProcess$", "--", "goal-cache-fixture"}
	spec.Limits.Runs = 6
	spec.Limits.Decisions = 10
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	changeGoal(t, engine, *admitted.Goal, "resume")
	held := waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.State == core.GoalHeld })
	if held.Usage.Runs != 4 {
		t.Fatalf("fixture did not run four admitted stages: %+v", held)
	}
	stages := []provider.Input{<-captured, <-captured, <-captured, <-captured}
	if stages[0].CacheKey != stages[1].CacheKey || stages[0].CacheKey != stages[3].CacheKey {
		t.Error("same-goal read-only stages did not preserve cache affinity")
	}
	if stages[0].CacheKey == stages[2].CacheKey {
		t.Error("write-authorized stage reused read-only affinity")
	}
	prefixEnd := strings.Index(stages[0].System, "role-specific-step-0")
	if prefixEnd < len(workspaceRules) || !strings.HasPrefix(stages[1].System, stages[0].System[:prefixEnd]) {
		t.Error("variable application instructions precede reusable workspace and intent material")
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	restored, err := engine.Goal(t.Context(), held.ID)
	if err != nil {
		t.Fatal(err)
	}
	changeGoal(t, engine, restored, "resume")
	waitGoal(t, engine, held.ID, func(g core.Goal) bool { return g.State == core.GoalHeld && g.Usage.Runs == 5 })
	afterRestart := <-captured
	stages = append(stages, afterRestart)
	if afterRestart.CacheKey != stages[0].CacheKey {
		t.Error("restart or progress changed same-authority affinity")
	}
	sessions := make(map[core.SessionID]bool)
	for _, run := range engine.List() {
		if run.Request.Goal == nil || run.Request.Goal.ID != held.ID {
			continue
		}
		if sessions[run.SessionID] || run.SessionIndex != 1 {
			t.Error("cache sharing merged real stage sessions")
		}
		sessions[run.SessionID] = true
	}
	if len(sessions) != 5 {
		t.Fatalf("real stage sessions = %d, want 5", len(sessions))
	}
	spec.RequestID = "different-goal"
	other, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	changeGoal(t, engine, *other.Goal, "resume")
	waitGoal(t, engine, other.GoalID, func(g core.Goal) bool { return g.State == core.GoalHeld })
	for range 4 {
		stage := <-captured
		if stage.CacheKey == stages[0].CacheKey || stage.CacheKey == stages[2].CacheKey {
			t.Error("different admitted goals shared cache affinity")
		}
		stages = append(stages, stage)
	}
	for _, stage := range stages {
		if len(stage.Messages) != 1 || stage.Messages[0].Role != provider.User ||
			stage.Messages[0].Native != nil || strings.Contains(stage.System, "author-only") {
			t.Error("independent stage inherited author history or native reasoning")
		}
	}
}

func TestGoalCachePolicyProcess(t *testing.T) {
	if !slices.Contains(os.Args, "goal-cache-fixture") {
		return
	}
	var input core.GoalPolicyInput
	if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil {
		t.Fatal(err)
	}
	goal := input.Goal
	stage := 0
	if len(goal.Checkpoint) != 0 {
		if err := json.Unmarshal(goal.Checkpoint, &stage); err != nil {
			t.Fatal(err)
		}
	}
	decision := core.GoalDecision{Sequence: goal.Sequence, PolicySHA: goal.Policy.SHA256}
	var payload any
	if stage == 4 || stage >= 6 {
		decision.Kind, payload = "hold", core.GoalHoldOperation{Reason: "cache fixture checkpoint"}
	} else {
		request := goal.Spec.Template
		request.SessionID = ""
		request.Prompt = fmt.Sprintf("cache-step-%d", stage)
		request.Instructions = fmt.Sprintf("role-specific-step-%d", stage)
		request.Mode, request.AllowWrite, request.AllowExec = "plan", false, false
		request.Evidence = nil
		if stage == 2 {
			request.Mode, request.AllowWrite = "work", true
		}
		decision.Kind, payload = "submit", request
	}
	var err error
	decision.Payload, err = json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	decision.Checkpoint, err = json.Marshal(stage + 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(decision); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}
