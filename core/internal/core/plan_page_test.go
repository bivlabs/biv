package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type planPageScript struct {
	mu      sync.Mutex
	offered map[string]bool
}

func (s *planPageScript) complete(_ context.Context, in provider.Input) (provider.Turn, error) {
	last := in.Messages[len(in.Messages)-1]
	if last.Role != provider.User {
		return provider.Turn{Text: "done"}, nil
	}
	s.mu.Lock()
	s.offered[last.Content] = slices.ContainsFunc(in.Tools, func(d provider.Tool) bool { return d.Name == "show_plan_page" })
	s.mu.Unlock()
	if last.Content == "plan" {
		return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "call-plan", Name: "show_plan_page", Arguments: json.RawMessage(`{"provider":"anthropic"}`)}}}, nil
	}
	return provider.Turn{Text: "done"}, nil
}

func TestPlanPageOfferedToLoopRunsAndAnswersOnlyTheAddress(t *testing.T) {
	script := &planPageScript{offered: map[string]bool{}}
	e, err := newTestEngine(t, t.Context(), fixtureConfig(t, core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{script.complete}}}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	legacy := request(t)
	legacy.RequestID, legacy.Prompt = "legacy", "legacy"
	offerRun(t, e, legacy)
	loop := request(t)
	loop.RequestID, loop.Prompt, loop.Loop = "plan", "plan", core.LoopRequest{Version: 1}
	run := offerRun(t, e, loop)
	script.mu.Lock()
	offered := map[string]bool{"legacy": script.offered["legacy"], "plan": script.offered["plan"]}
	script.mu.Unlock()
	if offered["legacy"] || !offered["plan"] {
		t.Fatalf("offers = %v", offered)
	}
	var results []string
	for _, ev := range runEvents(t, e, run.ID) {
		if m := ev.Message; m != nil && m.Role == provider.ToolRole && m.ToolCallID == "call-plan" {
			if m.IsError {
				t.Fatal(m.Content)
			}
			results = append(results, m.Content)
		}
	}
	var got struct{ Provider, Address string }
	if len(results) != 1 || json.Unmarshal([]byte(results[0]), &got) != nil ||
		got.Provider != "anthropic" || got.Address != provider.ClaudePlanPage {
		t.Fatalf("tool results %q", results)
	}
}

func TestRouteAskedMarksOnlyARouteChange(t *testing.T) {
	r := request(t)
	r.RouteAsked = true
	if _, err := core.ParseRequest(r); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("route_asked without a route change: %v", err)
	}
	r.AllowRouteChange = true
	if _, err := core.ParseRequest(r); err != nil {
		t.Fatal(err)
	}
}
