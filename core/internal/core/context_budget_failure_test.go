package core_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestUnsupportedPreflightPreventsPaidManualCompaction(t *testing.T) {
	var modelCalls, compactCalls, countCalls atomic.Int32
	adapter := countingBackend{
		compactBackend: compactBackend{
			backend: backend{func(context.Context, provider.Input) (provider.Turn, error) {
				modelCalls.Add(1)
				return provider.Turn{Text: "done"}, nil
			}},
			compact: func(context.Context, provider.Input) (provider.Compacted, error) {
				compactCalls.Add(1)
				return provider.Compacted{}, errors.New("unexpected compaction")
			},
		},
		count: func(context.Context, provider.Input) (provider.TokenCount, error) {
			countCalls.Add(1)
			return provider.TokenCount{}, errors.New("unexpected count")
		},
	}
	engine := budgetEngine(t, adapter)
	input := request(t)
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	completed(t, engine, first.ID)
	input.RequestID, input.SessionID, input.Compact, input.ContextWindowTokens = "unsupported", first.SessionID, true, 1000
	second, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, second.ID); final.State != core.Failed ||
		modelCalls.Load() != 1 || compactCalls.Load() != 0 || countCalls.Load() != 0 {
		t.Fatalf("unsupported counter triggered paid work: %+v", final)
	}
}

func TestCancellationDuringPreflightPreventsGeneration(t *testing.T) {
	started := make(chan struct{})
	var modelCalls atomic.Int32
	adapter := countingBackend{
		kind: provider.ProviderCount,
		compactBackend: compactBackend{backend: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			modelCalls.Add(1)
			return provider.Turn{}, nil
		}}},
		count: func(ctx context.Context, _ provider.Input) (provider.TokenCount, error) {
			close(started)
			<-ctx.Done()
			return provider.TokenCount{}, ctx.Err()
		},
	}
	engine := budgetEngine(t, adapter)
	input := request(t)
	input.ContextWindowTokens = 1000
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("count did not start")
	}
	if err := engine.Cancel(run.ID); err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, run.ID); final.State != core.Cancelled || modelCalls.Load() != 0 {
		t.Fatalf("cancelled count became generation: %+v", final)
	}
}

func TestContextWindowRequiresAUsableInputBudget(t *testing.T) {
	for _, test := range []struct{ window, margin int64 }{
		{-1, 0}, {0, 1}, {100, 0}, {110, 10}, {1000, -1}, {1<<30 + 1, 0},
	} {
		input := request(t)
		input.ContextWindowTokens, input.ContextMarginTokens = test.window, test.margin
		if _, err := core.ParseRequest(input); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("invalid context budget accepted: %+v, %v", test, err)
		}
	}
}
