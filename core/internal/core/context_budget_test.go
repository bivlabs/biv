package core_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type countingBackend struct {
	compactBackend
	count func(context.Context, provider.Input) (provider.TokenCount, error)
	kind  provider.TokenCountKind
}

func (b countingBackend) TokenCounting(provider.AuthMode) provider.TokenCountKind { return b.kind }
func (b countingBackend) CountTokens(ctx context.Context, in provider.Input) (provider.TokenCount, error) {
	return b.count(ctx, in)
}

func TestPreflightBudgetReservesOutputAndMarginAndKeepsZeroCounts(t *testing.T) {
	for _, test := range []struct {
		name  string
		count int64
		fail  bool
	}{
		{"measured zero", 0, false},
		{"exact fit", 20, false},
		{"over budget", 21, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := request(t)
			input.ContextWindowTokens, input.ContextMarginTokens = 130, 10
			var modelCalls atomic.Int32
			adapter := countingBackend{
				kind: provider.ProviderEstimate,
				compactBackend: compactBackend{backend: backend{func(context.Context, provider.Input) (provider.Turn, error) {
					modelCalls.Add(1)
					return provider.Turn{Text: "done"}, nil
				}}},
				count: func(_ context.Context, in provider.Input) (provider.TokenCount, error) {
					if len(in.Messages) != 1 || in.Messages[0].Content != input.Prompt || in.MaxTokens != 100 || len(in.Tools) == 0 || in.System == "" {
						return provider.TokenCount{}, errors.New("preflight omitted current generation input")
					}
					return provider.TokenCount{InputTokens: test.count, Kind: provider.ProviderEstimate, Source: "fixture"}, nil
				},
			}
			engine := budgetEngine(t, adapter)
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			if test.fail && (final.State != core.Failed || modelCalls.Load() != 0) ||
				!test.fail && (final.State != core.Completed || modelCalls.Load() != 1) {
				t.Fatalf("incorrect admission: %+v model calls=%d", final, modelCalls.Load())
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			var observed int
			for _, event := range events {
				if c := event.Context; c != nil {
					observed++
					if c.InputBudgetTokens != 20 || c.OutputReserveTokens != 100 || c.MarginTokens != 10 ||
						c.TokenCount == nil || c.TokenCount.InputTokens != test.count || c.TokenCount.Kind != provider.ProviderEstimate ||
						c.CountDurationMS == nil || c.Stage != "before" {
						t.Fatalf("incorrect budget observation: %+v", c)
					}
				}
			}
			if observed != 1 {
				t.Fatalf("budget observations = %d", observed)
			}
		})
	}
}

func TestPreflightCountsToolResultsAndRecountsBeforeInstallingCompaction(t *testing.T) {
	for _, test := range []struct {
		name       string
		after      int64
		countError bool
	}{
		{"fits after compaction", 80, false},
		{"tail still too large", 100, false},
		{"recount fails", 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := request(t)
			input.ContextWindowTokens, input.ContextMarginTokens = 200, 10
			if err := os.WriteFile(filepath.Join(input.Workspace, "note"), []byte("new-tool-result"), 0600); err != nil {
				t.Fatal(err)
			}
			var modelCalls, compactCalls, countCalls atomic.Int32
			adapter := countingBackend{
				kind: provider.ProviderCount,
				compactBackend: compactBackend{
					backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
						if modelCalls.Add(1) == 1 {
							return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "c", Name: "read_file", Arguments: []byte(`{"path":"note"}`)}}}, nil
						}
						if in.Messages[0].Content != "summary" || in.Messages[len(in.Messages)-1].Content != "new-tool-result" {
							return provider.Turn{}, errors.New("admitted context lost the tool tail")
						}
						return provider.Turn{Text: "done"}, nil
					}},
					compact: func(_ context.Context, in provider.Input) (provider.Compacted, error) {
						compactCalls.Add(1)
						if len(in.Messages) != 1 || in.Messages[0].Content != input.Prompt {
							return provider.Compacted{}, errors.New("compaction consumed the tool tail")
						}
						return provider.Compacted{Messages: []provider.Message{{Role: provider.Assistant, Content: "summary"}}}, nil
					},
				},
				count: func(_ context.Context, in provider.Input) (provider.TokenCount, error) {
					countCalls.Add(1)
					tokens := int64(20)
					if len(in.Messages) > 1 {
						if in.Messages[len(in.Messages)-1].Content != "new-tool-result" || in.MaxTokens != 100 {
							return provider.TokenCount{}, errors.New("count did not use the complete generation tail or output limit")
						}
						tokens = 110
						if in.Messages[0].Content == "summary" {
							if len(in.Messages) < 4 || !strings.HasPrefix(in.Messages[1].Content, "\n\nCanonical input sources") {
								return provider.TokenCount{}, errors.New("recount omitted restored input references")
							}
							if test.countError {
								return provider.TokenCount{}, provider.ErrAuthentication
							}
							tokens = test.after
						}
					}
					return provider.TokenCount{InputTokens: tokens, Kind: provider.ProviderCount, Source: "fixture"}, nil
				},
			}
			engine := budgetEngine(t, adapter)
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			wantState, wantModels, wantCheckpoints := core.Completed, int32(2), 1
			if test.countError || test.after > 90 {
				wantState, wantModels, wantCheckpoints = core.Failed, 1, 0
			}
			if final.State != wantState || modelCalls.Load() != wantModels || compactCalls.Load() != 1 || countCalls.Load() != 3 {
				t.Fatalf("admission/call counts incorrect: %+v model=%d compact=%d count=%d", final, modelCalls.Load(), compactCalls.Load(), countCalls.Load())
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			checkpoints, afterChecks := 0, 0
			for _, event := range events {
				if event.Checkpoint != nil {
					checkpoints++
				}
				if c := event.Context; c != nil && c.Stage == "after_compaction" {
					afterChecks++
					if test.countError && (c.TokenCount != nil || c.Decision != "reject") {
						t.Fatal("failed recount became a measured zero")
					}
					if !test.countError && (c.TokenCount == nil || c.TokenCount.InputTokens != test.after || c.InputBudgetTokens != 90) {
						t.Fatalf("recount was not persisted: %+v", c)
					}
				}
			}
			if checkpoints != wantCheckpoints || afterChecks != 1 {
				t.Fatalf("checkpoint committed before recount: checkpoints=%d after checks=%d", checkpoints, afterChecks)
			}
		})
	}
}

func budgetEngine(t *testing.T, adapter provider.Backend, concurrency ...core.ModelConcurrency) *core.Engine {
	t.Helper()
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}}
	if len(concurrency) > 0 {
		config.ModelConcurrency = concurrency[0]
	}
	engine, err := newTestEngine(t, t.Context(), fixtureConfig(t, config))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return engine
}
