package core_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestModelRetryDoesNotReplayCompletedToolEffects(t *testing.T) {
	input := request(t)
	input.AllowExec, input.MaxRetries = true, 1
	var calls atomic.Int32
	adapter := backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		switch calls.Add(1) {
		case 1:
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "append", Name: "run_command",
				Arguments: []byte(`{"argv":["/bin/sh","-c","printf x >> effect"],"timeout_seconds":5}`)}}}, nil
		case 2:
			return provider.Turn{}, &provider.HTTPError{Status: 503, Code: "server_is_overloaded", HasRetryAfter: true}
		default:
			if in.Messages[len(in.Messages)-1].ToolCallID != "append" {
				return provider.Turn{}, errors.New("retry lost the original tool result")
			}
			return provider.Turn{Text: "done"}, nil
		}
	}}
	engine := budgetEngine(t, adapter)
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed || calls.Load() != 3 {
		t.Fatalf("bounded recovery failed: %+v calls=%d", final, calls.Load())
	}
	data, err := os.ReadFile(filepath.Join(input.Workspace, "effect"))
	if err != nil || string(data) != "x" {
		t.Fatalf("completed command was replayed: %q %v", data, err)
	}
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var attempts []int
	for _, event := range events {
		if event.ModelMetrics != nil && event.ModelMetrics.Turn == 2 {
			attempts = append(attempts, event.ModelMetrics.Attempt)
		}
	}
	if len(attempts) != 2 || attempts[0] != 1 || attempts[1] != 2 {
		t.Fatalf("retry attempts lost from observations: %v", attempts)
	}
}

func TestPartialOutputAndBudgetErrorsAreNotAutomaticallyReplayed(t *testing.T) {
	for _, test := range []struct {
		name    string
		text    string
		failure error
	}{
		{"partial response", "partial output", &provider.HTTPError{Status: 529}},
		{"quota", "", &provider.HTTPError{Status: 429, Code: "insufficient_quota", HasRetryAfter: true}},
		{"unknown rate error", "", &provider.HTTPError{Status: 429}},
		{"ambiguous transport", "", errors.New("transport outcome unknown")},
		{"output limit", "", provider.ErrOutputLimit},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			adapter := streamingBackend{backend{func(context.Context, provider.Input) (provider.Turn, error) {
				calls.Add(1)
				return provider.Turn{Text: test.text}, test.failure
			}}}
			engine := budgetEngine(t, adapter)
			input := request(t)
			input.MaxRetries = 3
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			if final.State != core.Failed || calls.Load() != 1 {
				t.Fatalf("unsafe retry became new execution: %+v calls=%d", final, calls.Load())
			}
			if final.Failure == nil || final.Failure.Action != "stop" || final.Failure.Attempt != 1 {
				t.Fatalf("stopped attempt is not recorded on the run: %+v", final.Failure)
			}
		})
	}
}

func TestIncompleteStreamBeforeOutputIsRetriedOnTheSameRoute(t *testing.T) {
	var calls atomic.Int32
	adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) {
		if calls.Add(1) == 1 {
			return provider.Turn{}, errors.Join(provider.ErrStreamIdle, provider.ErrIncompleteStream)
		}
		return provider.Turn{Text: "done"}, nil
	}}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}, RetryBaseDelay: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	input := request(t)
	input.MaxRetries = 1
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Completed || calls.Load() != 2 {
		t.Fatalf("an idle stream before any output was not retried: %+v calls=%d", final, calls.Load())
	}
}

func TestProviderWaitLongerThanAMinuteStopsInsteadOfWaiting(t *testing.T) {
	var calls atomic.Int32
	adapter := backend{func(context.Context, provider.Input) (provider.Turn, error) {
		calls.Add(1)
		return provider.Turn{}, &provider.HTTPError{Status: 529, HasRetryAfter: true, RetryAfter: 2 * time.Minute}
	}}
	engine := budgetEngine(t, adapter)
	input := request(t)
	input.MaxRetries, input.Timeout = 5, 0
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, run.ID)
	if final.State != core.Failed || calls.Load() != 1 || final.Failure == nil || final.Failure.Action != "stop" {
		t.Fatalf("a two-minute Retry-After was waited out or retried: %+v calls=%d", final.Failure, calls.Load())
	}
}
