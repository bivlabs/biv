package core_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type modelBackend struct {
	countingBackend
	info provider.ModelInfo
}

func (b modelBackend) DescribeModel(context.Context, string, provider.Credential) (provider.ModelInfo, error) {
	return b.info, nil
}

func TestModelLimitsAreResolvedWithoutChangingTheSelectedModelOrGuessing(t *testing.T) {
	window, output, small, oversized := int64(200), int64(1000), int64(99), int64(core.MaxOutputTokens+1)
	fits := int64(50)
	for _, test := range []struct {
		name        string
		route       provider.Name
		modelLimits bool
		maxTokens   int
		known       bool
		explicit    int64
		outputLimit *int64
		retired     bool
		budget      int
		want        core.State
		wantTokens  int
	}{
		{name: "reported window", modelLimits: true, maxTokens: 100, known: true, outputLimit: &output, want: core.Completed, wantTokens: 100},
		{name: "unknown window", modelLimits: true, maxTokens: 100, outputLimit: &output, want: core.Failed},
		{name: "explicit unknown window", modelLimits: true, maxTokens: 100, explicit: 300, outputLimit: &output, want: core.Completed, wantTokens: 100},
		{name: "oversized override", modelLimits: true, maxTokens: 100, known: true, explicit: 201, outputLimit: &output, want: core.Failed},
		{name: "oversized output", modelLimits: true, maxTokens: 100, known: true, outputLimit: &small, want: core.Failed},
		{name: "retired with limits", modelLimits: true, maxTokens: 100, known: true, outputLimit: &output, retired: true, want: core.Failed},
		{name: "model maximum reserved before preflight", modelLimits: true, known: true, outputLimit: &fits, want: core.Completed, wantTokens: 50},
		{name: "model maximum only", known: true, outputLimit: &output, want: core.Completed, wantTokens: 1000},
		{name: "model maximum ignores lifecycle", outputLimit: &output, retired: true, want: core.Completed, wantTokens: 1000},
		{name: "unknown OpenAI maximum sends no limit", want: core.Completed},
		{name: "reported maximum above request bound", outputLimit: &oversized, want: core.Failed},
		{name: "Anthropic model maximum", route: provider.Anthropic, outputLimit: &output, want: core.Completed, wantTokens: 1000},
		{name: "unknown Anthropic maximum", route: provider.Anthropic, want: core.Failed},
		{name: "thinking budget checked after resolution", route: provider.Anthropic, outputLimit: &output, budget: 1024, want: core.Failed},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			input := request(t)
			if test.route != "" {
				input.Provider = test.route
			}
			input.ModelLimits, input.MaxTokens, input.ContextWindowTokens = test.modelLimits, test.maxTokens, test.explicit
			if test.modelLimits {
				input.ContextMarginTokens = 10
			}
			if test.budget != 0 {
				input.Reasoning = provider.Reasoning{Thinking: "enabled", BudgetTokens: test.budget}
			}
			info := provider.ModelInfo{Model: input.Model, RequestedModel: input.Model, Native: []byte(`{"unknown":true}`),
				MaxOutputTokens: test.outputLimit}
			if test.known {
				info.ContextWindowTokens, info.MaxContextWindowTokens = &window, &window
			}
			if test.retired {
				info.Lifecycle = "retired"
			}
			adapter := modelBackend{info: info, countingBackend: countingBackend{
				kind: provider.ProviderCount,
				compactBackend: compactBackend{backend: backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
					calls.Add(1)
					if in.Model != input.Model || in.MaxTokens != test.wantTokens {
						return provider.Turn{}, errors.New("metadata changed the selected model or output request")
					}
					return provider.Turn{Text: "done"}, nil
				}}},
				count: func(context.Context, provider.Input) (provider.TokenCount, error) {
					return provider.TokenCount{InputTokens: 80, Kind: provider.ProviderCount}, nil
				},
			}}
			engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{input.Provider: adapter}})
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
			final := completed(t, engine, run.ID)
			if final.State != test.want {
				t.Fatalf("metadata admission failed: %+v", final)
			}
			if test.want == core.Failed && calls.Load() != 0 {
				t.Fatal("invalid metadata budget reached generation")
			}
			if final.Request.MaxTokens != test.maxTokens {
				t.Fatalf("stored request lost the caller's output limit: %d", final.Request.MaxTokens)
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			inspected := false
			for _, event := range events {
				inspected = inspected || event.Kind == "model_info" && event.ModelInfo != nil
				if event.Context != nil && event.Context.WindowTokens > 0 {
					if !test.modelLimits {
						t.Fatalf("output-only inspection applied a context window: %+v", event.Context)
					}
					wantWindow := test.explicit
					if wantWindow == 0 {
						wantWindow = window
					}
					if event.Context.InputBudgetTokens != wantWindow-int64(test.wantTokens)-10 {
						t.Fatalf("output/margin reserve lost: %+v", event.Context)
					}
				}
			}
			if !inspected {
				t.Fatal("model metadata used for limits was not journaled")
			}
		})
	}
}
