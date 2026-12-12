package core_test

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

func TestAGoalWaitsForAPlanResetInsteadOfHolding(t *testing.T) {
	var mu sync.Mutex
	var models []string
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		mu.Lock()
		models = append(models, in.Model)
		mu.Unlock()
		return provider.Turn{Text: "done"}, nil
	}}
	start := time.Now().Add(time.Hour).UTC()
	var clock atomic.Int64
	clock.Store(start.UnixNano())
	config := core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter, provider.Anthropic: adapter},
		Clock:    func() time.Time { return time.Unix(0, clock.Load()) }}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "build",
		Primary:  modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5"},
		Fallback: &modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"},
		SwitchAt: 20, StopAt: 3}}); err != nil {
		t.Fatal(err)
	}
	reset := start.Add(time.Millisecond)
	for _, name := range []string{"anthropic", "openai"} {
		if err := engine.Quota.Record(quota.Status{Provider: name, Auth: "oauth", ObservedAt: start, Source: "query",
			Windows: []quota.Window{{Name: "five_hour", UsedPercent: 99, ResetAt: &reset}}}); err != nil {
			t.Fatal(err)
		}
	}
	input := request(t)
	input.Prompt = "slot-build"
	spec := goalSpec(t, engine, input)
	spec.ModelSlots = []string{"build"}
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	goal := changeGoal(t, engine, *admitted.Goal, "resume")
	waiting := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return strings.Contains(g.Reason, "stop line") })
	if waiting.State != core.GoalActive || waiting.Usage.Runs != 0 {
		t.Fatalf("a plan stop held the goal or spent a run: %+v", waiting)
	}
	if wait := waiting.PlanWait; wait == nil || wait.Slot != "build" || wait.StopAt != 3 || wait.ResetAt == nil ||
		wait.ResetAt.Sub(reset).Abs() > time.Second || len(wait.Routes) != 2 || wait.Routes[0].Role != "primary" ||
		wait.Routes[0].Provider != "anthropic" || wait.Routes[0].LeftPercent == nil || *wait.Routes[0].LeftPercent != 1 ||
		wait.Routes[1].Provider != "openai" || wait.Routes[1].LeftPercent == nil || *wait.Routes[1].LeftPercent != 1 {
		t.Fatalf("the waiting goal did not name its stop: %+v", waiting.PlanWait)
	}
	clock.Store(reset.Add(time.Second).UnixNano())
	held := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld })
	mu.Lock()
	seen := strings.Join(models, ",")
	mu.Unlock()
	if held.Reason != "fixture reached its held outcome" || seen != "claude-sonnet-5-5" || held.Usage.Runs != 1 || held.PlanWait != nil {
		t.Fatalf("after the reset the goal held with %q (plan wait %+v) and the model saw %q", held.Reason, held.PlanWait, seen)
	}
}

func TestAGoalWaitsForASignInAndGoesOnByItself(t *testing.T) {
	var mu sync.Mutex
	var models []string
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		mu.Lock()
		models = append(models, in.Model)
		mu.Unlock()
		return provider.Turn{Text: "done"}, nil
	}}
	config := core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter, provider.Anthropic: claudeCodeOff{adapter}}}
	engine, err := newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "build",
		Primary: modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5"}, SwitchAt: 20, StopAt: 3}}); err != nil {
		t.Fatal(err)
	}
	input := request(t)
	input.Prompt = "slot-build"
	spec := goalSpec(t, engine, input)
	spec.ModelSlots = []string{"build"}
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	goal := changeGoal(t, engine, *admitted.Goal, "resume")
	waiting := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.SlotWait != nil })
	want := core.SlotRouteOff{Role: "primary", Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5", Reason: "claude_code_route_off"}
	if wait := waiting.SlotWait; waiting.State != core.GoalActive || waiting.Usage.Runs != 0 ||
		!strings.HasPrefix(waiting.Reason, core.ErrSlotUnavailable.Error()) || wait.Slot != "build" || wait.CheckedAt.IsZero() ||
		len(wait.Routes) != 1 || wait.Routes[0] != want {
		t.Fatalf("the goal did not wait naming the missing sign-in: %+v %+v", waiting, waiting.SlotWait)
	}
	engine.SetOAuthBackend(provider.Anthropic, claudeCode{adapter, claudeLogin(nil)})
	held := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld })
	mu.Lock()
	seen := strings.Join(models, ",")
	mu.Unlock()
	if held.Reason != "fixture reached its held outcome" || seen != "claude-sonnet-5-5" || held.Usage.Runs != 1 || held.SlotWait != nil {
		t.Fatalf("after the sign-in the goal held with %q (slot wait %+v) and the model saw %q", held.Reason, held.SlotWait, seen)
	}
}

func TestAGoalRunMayNameOneOfItsModelSlots(t *testing.T) {
	for _, tc := range []struct {
		name, prompt, model, reason string
	}{
		{"a listed slot", "slot-build", "claude-sonnet-5-5", "fixture reached its held outcome"},
		{"an unlisted slot", "slot-plan", "", "is not one this goal may use"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var models []string
			adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				mu.Lock()
				models = append(models, in.Model)
				mu.Unlock()
				return provider.Turn{Text: "done"}, nil
			}}
			config := core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: t.TempDir(), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter, provider.Anthropic: adapter}}
			engine, err := newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "build",
				Primary:  modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5"},
				Fallback: &modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"},
				SwitchAt: 20, StopAt: 3}}); err != nil {
				t.Fatal(err)
			}
			input := request(t)
			input.Prompt = tc.prompt
			spec := goalSpec(t, engine, input)
			spec.ModelSlots = []string{"build"}
			admitted, err := engine.CreateGoal(t.Context(), spec)
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.StartGoals(filepath.Join(config.Directory, "core.sock")); err != nil {
				t.Fatal(err)
			}
			goal := changeGoal(t, engine, *admitted.Goal, "resume")
			held := waitGoal(t, engine, goal.ID, func(g core.Goal) bool { return g.State == core.GoalHeld })
			mu.Lock()
			seen := strings.Join(models, ",")
			mu.Unlock()
			if !strings.Contains(held.Reason, tc.reason) || seen != tc.model {
				t.Fatalf("the goal held with %q after the model saw %q", held.Reason, seen)
			}
			for _, run := range engine.List() {
				if run.Request.Goal != nil && (run.Request.ModelSlot != "build" || run.Request.ModelChoice == nil ||
					run.Request.Provider != provider.Anthropic) {
					t.Fatalf("a goal run kept route %s/%s for slot %q", run.Request.Provider, run.Request.Model, run.Request.ModelSlot)
				}
			}
		})
	}
}
