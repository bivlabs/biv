package core_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type scheduledOperationBackend struct {
	countingBackend
	calls *atomic.Int32
}

func (b scheduledOperationBackend) DescribeModel(_ context.Context, model string, _ provider.Credential) (provider.ModelInfo, error) {
	b.calls.Add(1)
	window := int64(1000)
	return provider.ModelInfo{Model: model, RequestedModel: model, ContextWindowTokens: &window}, nil
}

func TestModelSchedulingIncludesCompactionCountAndInspection(t *testing.T) {
	for _, purpose := range []string{"compaction", "token_count", "model_inspection"} {
		t.Run(purpose, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			entered, release := make(chan struct{}, 1), make(chan struct{})
			var operations atomic.Int32
			adapter := scheduledOperationBackend{calls: &operations, countingBackend: countingBackend{
				kind: provider.ProviderCount,
				compactBackend: compactBackend{
					backend: backend{func(ctx context.Context, input provider.Input) (provider.Turn, error) {
						if input.Messages[len(input.Messages)-1].Content == "occupy-slot" {
							entered <- struct{}{}
							select {
							case <-release:
							case <-ctx.Done():
								return provider.Turn{}, ctx.Err()
							}
						}
						return provider.Turn{Text: "done"}, nil
					}},
					compact: func(context.Context, provider.Input) (provider.Compacted, error) {
						operations.Add(1)
						return provider.Compacted{Messages: []provider.Message{{Role: provider.Assistant, Content: "summary"}}}, nil
					},
				},
				count: func(context.Context, provider.Input) (provider.TokenCount, error) {
					operations.Add(1)
					return provider.TokenCount{InputTokens: 1, Kind: provider.ProviderCount}, nil
				},
			}}
			engine, err := newTestEngine(t, ctx, core.Config{Directory: t.TempDir(), Credentials: credentials{},
				Backends:         map[provider.Name]provider.Backend{provider.OpenAI: adapter},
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
			seed, err := engine.Submit(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, seed.ID); final.State != core.Completed {
				t.Fatal("seed history failed")
			}
			seeded := operations.Load()
			blocker := input
			blocker.RequestID, blocker.Prompt = "blocker", "occupy-slot"
			if _, err := engine.Submit(ctx, blocker); err != nil {
				t.Fatal(err)
			}
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("fixture did not occupy the model slot")
			}
			input.RequestID = "candidate"
			switch purpose {
			case "compaction":
				input.Compact, input.SessionID = true, seed.SessionID
			case "token_count":
				input.ContextWindowTokens, input.ContextMarginTokens = 1000, 10
			case "model_inspection":
				input.ModelLimits, input.ContextMarginTokens = true, 10
			}
			waiting, err := engine.Submit(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			if err := modelWaitEvent(ctx, engine, waiting.ID); err != nil {
				t.Fatal(err)
			}
			snapshot := engine.ModelScheduling(input.Workspace)
			if len(snapshot.Waiting) != 1 || snapshot.Waiting[0].Purpose != purpose || operations.Load() != seeded {
				t.Fatalf("operation bypassed the shared slot: %+v calls=%d", snapshot, operations.Load())
			}
			if err := engine.Cancel(waiting.ID); err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, waiting.ID); final.State != core.Cancelled || operations.Load() != seeded {
				t.Fatal("cancelled auxiliary operation invoked its provider")
			}
			close(release)
		})
	}
}
