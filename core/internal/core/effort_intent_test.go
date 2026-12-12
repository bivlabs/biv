package core_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
)

type effortInspector struct {
	backend
	describes *atomic.Int32
}

func (b effortInspector) DescribeModel(_ context.Context, model string, _ provider.Credential) (provider.ModelInfo, error) {
	b.describes.Add(1)
	return provider.ModelInfo{Model: model, RequestedModel: model, Native: []byte(`{}`), ReasoningEfforts: []string{"low", "high"}}, nil
}

func effortEngine(t *testing.T) (*core.Engine, *atomic.Int32) {
	t.Helper()
	describes := &atomic.Int32{}
	answer := backend{func(context.Context, provider.Input) (provider.Turn, error) { return provider.Turn{Text: "done"}, nil }}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: effortInspector{answer, describes},
			provider.Anthropic: namedBackend{backend: answer}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "build",
		Primary:  modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol", Effort: "medium"},
		Fallback: &modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5"},
		SwitchAt: 20, StopAt: 3}}); err != nil {
		t.Fatal(err)
	}
	return engine, describes
}

func TestEffortIntentResolvesAgainstTheModelEachTurnRunsOn(t *testing.T) {
	later := time.Now().Add(3 * time.Hour).UTC()
	for _, tc := range []struct {
		name              string
		openai, anthropic float64
		intent            string
		known             bool
		model, effort     string
	}{
		{"harder on the primary", -1, -1, "highest", true, "gpt-6.1-sol", "high"},
		{"quicker on the primary", -1, -1, "lowest", true, "gpt-6.1-sol", "low"},
		{"a level the primary does not offer keeps its own", -1, -1, "xhigh", true, "gpt-6.1-sol", "medium"},
		{"efforts not yet kept keep the slot's own", -1, -1, "highest", false, "gpt-6.1-sol", "medium"},
		{"past the switch line the fallback keeps its own", 85, 40, "highest", true, "claude-sonnet-5-5", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine, describes := effortEngine(t)
			if tc.openai >= 0 {
				planUsed(t, engine, "openai", tc.openai, later)
				planUsed(t, engine, "anthropic", tc.anthropic, later)
			}
			if tc.known {
				for range 2 {
					core.KnowEfforts(t.Context(), engine, core.Request{Provider: provider.OpenAI, Auth: provider.OAuth, Model: "gpt-6.1-sol"})
					core.KnowEfforts(t.Context(), engine, core.Request{Provider: provider.Anthropic, Auth: provider.OAuth, Model: "claude-sonnet-5-5"})
				}
				if got := describes.Load(); got != 1 {
					t.Fatalf("a fresh description was looked up %d times", got)
				}
			}
			input := slotRequest(t, "effort")
			input.Loop, input.EffortIntent = core.LoopRequest{Version: 1}, tc.intent
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			if final.State != core.Completed || final.Request.Model != tc.model || final.Request.Reasoning.Effort != tc.effort ||
				final.Request.EffortIntent != tc.intent || final.Request.ModelSlot != "build" || final.Request.RouteAsked {
				t.Fatalf("ran %s on %s at effort %q (intent %q, slot %q)", final.State, final.Request.Model,
					final.Request.Reasoning.Effort, final.Request.EffortIntent, final.Request.ModelSlot)
			}
		})
	}
}

func TestARetriedEffortIntentMatchesTheEffortItResolvedTo(t *testing.T) {
	engine, _ := effortEngine(t)
	input := request(t)
	input.RequestID, input.Auth, input.Model = "retry", provider.OAuth, "gpt-6.1-sol"
	input.Loop, input.EffortIntent = core.LoopRequest{Version: 1}, "highest"
	core.KnowEfforts(t.Context(), engine, input)
	first, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, first.ID); final.Request.Reasoning.Effort != "high" {
		t.Fatalf("the first submission ran at %q", final.Request.Reasoning.Effort)
	}
	again, err := engine.Submit(t.Context(), input)
	if err != nil || again.ID != first.ID {
		t.Fatalf("the retry was %s: %v", again.ID, err)
	}
}

func TestEffortIntentIsAcceptedOnlyOnLoopTurns(t *testing.T) {
	for _, tc := range []struct {
		intent string
		loop   bool
		ok     bool
	}{
		{"highest", true, true}, {"medium", true, true}, {"highest", false, false},
		{"default", true, false}, {"HIGH", true, false},
	} {
		input := request(t)
		input.EffortIntent = tc.intent
		if tc.loop {
			input.Loop = core.LoopRequest{Version: 1}
		}
		if _, err := core.ParseRequest(input); (err == nil) != tc.ok || err != nil && !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("intent %q loop %t: %v", tc.intent, tc.loop, err)
		}
	}
}
