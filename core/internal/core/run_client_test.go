package core_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestTaskChildKeepsTheSubmittingClient(t *testing.T) {
	adapter := backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "hold" {
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		return provider.Turn{Text: "child done"}, nil
	}}
	engine := budgetEngine(t, adapter)
	input := request(t)
	input.Prompt, input.MaxTasks, input.ClientID = "hold", 1, "client_fixture"
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	child, err := engine.Delegate(t.Context(), parent.ID, core.TaskRequest{RequestID: "child", Prompt: "inspect",
		MaxTurns: 1, MaxTokens: 64, Timeout: input.Timeout})
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, child.ID); final.State != core.Completed || final.Request.ClientID != "client_fixture" {
		t.Fatalf("child ended %s with client %q", final.State, final.Request.ClientID)
	}
	invalid := request(t)
	invalid.ClientID = "client fixture"
	if _, err := core.ParseRequest(invalid); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("an invalid client identity parsed: %v", err)
	}
}

func TestGoalLaunchedRunKeepsTheGoalsClient(t *testing.T) {
	engine := goalFixtureEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, nil
	}})
	input := request(t)
	input.Prompt, input.ClientID = "hold-after-submit", "client_fixture"
	spec := goalSpec(t, engine, input)
	spec.Limits.Runs = 1
	admitted, err := engine.CreateGoal(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(t.TempDir(), "core.sock")); err != nil {
		t.Fatal(err)
	}
	changeGoal(t, engine, *admitted.Goal, "resume")
	waitGoal(t, engine, admitted.GoalID, func(g core.Goal) bool { return g.Usage.Runs == 1 })
	runs := engine.List()
	if len(runs) != 1 || runs[0].Request.Goal == nil || runs[0].Request.ClientID != "client_fixture" {
		t.Fatalf("goal run lost its client: %+v", runs)
	}
}
