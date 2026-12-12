package core_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type backend struct {
	complete func(context.Context, provider.Input) (provider.Turn, error)
}

func TestApplicationInstructionsReachTheModelBoundary(t *testing.T) {
	input := request(t)
	input.Instructions = "opaque-client-policy-42"
	received := make(chan string, 1)
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		received <- in.System
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed {
		t.Fatalf("client instructions did not reach a completed run: %+v", final)
	}
	if system := <-received; !strings.Contains(system, input.Instructions) {
		t.Fatal("application-owned instruction field was lost at the model boundary")
	}
	input.Instructions = strings.Repeat("x", (64<<10)+1)
	if _, err := core.ParseRequest(input); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("oversized application instructions were accepted: %v", err)
	}
}

func (b backend) Complete(ctx context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	return b.complete(ctx, in)
}
func (backend) BeginOAuth(string) (provider.Login, error) {
	return provider.Login{}, provider.ErrInvalidInput
}
func (backend) ExchangeOAuth(context.Context, provider.Login, string) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrInvalidInput
}
func (backend) RefreshOAuth(context.Context, provider.Credential) (provider.Credential, error) {
	return provider.Credential{}, provider.ErrInvalidInput
}

type credentials struct{}

func (credentials) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

func request(t *testing.T) core.Request {
	t.Helper()
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	value, err := core.ParseRequest(core.Request{RequestID: "submit-once", Provider: provider.OpenAI,
		Auth: provider.APIKey, Model: "fixture", Prompt: "work", Mode: "work",
		Workspace: workspace, MaxTokens: 100, MaxTurns: 2, Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func completed(t *testing.T, engine *core.Engine, id core.RunID) core.Run {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for {
		run, _, changed, err := engine.Snapshot(id, 0)
		if err != nil {
			t.Fatal(err)
		}
		if run.State != core.Running {
			return run
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("run did not reach a terminal event")
		}
	}
}

func TestDuplicateSubmissionExecutesOnceAndRejectsChangedPayload(t *testing.T) {
	gate, started := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	adapter := backend{func(ctx context.Context, _ provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-gate:
			return provider.Turn{Text: "done"}, nil
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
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
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("model request never started")
	}
	second, err := engine.Submit(t.Context(), input)
	if err != nil || first.ID != second.ID {
		t.Fatalf("idempotency receipt lost: %v %v", second, err)
	}
	changed := input
	changed.Prompt = "different task"
	if _, err := engine.Submit(t.Context(), changed); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("reused ID accepted different content: %v", err)
	}
	close(gate)
	if run := completed(t, engine, first.ID); run.State != core.Completed || calls.Load() != 1 {
		t.Fatalf("duplicate execution: %+v calls=%d", run, calls.Load())
	}
}

var newTestEngine = activefixture.New
