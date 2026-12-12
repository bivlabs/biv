package core_test

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestModelQueueCancellationDoesNotSpendGoalCallBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	started, release := make(chan struct{}, 2), make(chan struct{})
	var calls atomic.Int32
	adapter := backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
		calls.Add(1)
		started <- struct{}{}
		select {
		case <-release:
			return provider.Turn{Text: "done"}, nil
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}}
	directory := t.TempDir()
	engine, err := newTestEngine(t, ctx, core.Config{PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t), Directory: directory,
		Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter},
		ModelConcurrency: core.ModelConcurrency{Total: 1}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input := request(t)
	input.Auth = provider.OAuth
	if _, err := engine.Submit(ctx, input); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("blocking call did not start")
	}
	input.Prompt = "hold-after-submit"
	spec := goalSpec(t, engine, input)
	admitted, err := engine.CreateGoal(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.StartGoals(filepath.Join(directory, "core.sock")); err != nil {
		t.Fatal(err)
	}
	goal := changeGoal(t, engine, *admitted.Goal, "resume")
	goal = waitGoal(t, engine, goal.ID, func(goal core.Goal) bool {
		return goal.Operation != nil && goal.Operation.RunID != ""
	})
	runID := goal.Operation.RunID
	if err := modelWaitEvent(ctx, engine, runID); err != nil {
		t.Fatal(err)
	}
	goal, err = engine.Goal(ctx, goal.ID)
	if err != nil || goal.Usage.ModelCalls != 0 || goal.Usage.Runs != 1 {
		t.Fatalf("queued goal spent model budget: %+v %v", goal.Usage, err)
	}
	retry, err := engine.CreateGoal(ctx, spec)
	if err != nil || retry.Goal.ID != goal.ID {
		t.Fatal("goal retry created another admission", err)
	}
	if err := engine.Cancel(runID); err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, runID); final.State != core.Cancelled {
		t.Fatal("queued goal run did not cancel", final.State)
	}
	goal, err = engine.Goal(ctx, goal.ID)
	if err != nil || goal.Usage.ModelCalls != 0 || calls.Load() != 1 {
		t.Fatalf("cancelled waiter spent or invoked a model: %+v calls=%d err=%v", goal.Usage, calls.Load(), err)
	}
	close(release)
}

type slowModelCredentials struct {
	started chan struct{}
	release chan struct{}
}

func (c slowModelCredentials) Get(ctx context.Context, name provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	if name == provider.OpenAI {
		close(c.started)
		select {
		case <-c.release:
		case <-ctx.Done():
			return provider.Credential{}, ctx.Err()
		}
	}
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

func TestCredentialPreparationDoesNotOccupySharedModelSlot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	creds := slowModelCredentials{started: make(chan struct{}), release: make(chan struct{})}
	entered := make(chan struct{}, 2)
	adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) {
		entered <- struct{}{}
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, ctx, core.Config{Directory: t.TempDir(), Credentials: creds,
		Backends:         map[provider.Name]provider.Backend{provider.OpenAI: adapter, provider.Anthropic: adapter},
		ModelConcurrency: core.ModelConcurrency{Total: 1}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input := request(t)
	slow, err := engine.Submit(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-creds.started:
	case <-ctx.Done():
		t.Fatal("credential fixture did not block")
	}
	fastInput := request(t)
	fastInput.RequestID, fastInput.Provider = "independent-provider", provider.Anthropic
	fast, err := engine.Submit(ctx, fastInput)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, fast.ID); final.State != core.Completed {
		t.Fatal("independent credentials were blocked by a model slot", final.Error)
	}
	select {
	case <-entered:
	default:
		t.Fatal("independent provider was never invoked")
	}
	close(creds.release)
	if final := completed(t, engine, slow.ID); final.State != core.Completed {
		t.Fatal("original credential route did not resume", final.Error)
	}
}
