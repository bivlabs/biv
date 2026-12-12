package present

import (
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestComparedPlanEstimate(t *testing.T) {
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	reset, otherReset := at.Add(time.Hour), at.Add(2*time.Hour)
	window := func(name string, used float64, reset *time.Time) []quota.Window {
		return []quota.Window{{Name: name, UsedPercent: used, ResetAt: reset}}
	}
	for _, tc := range []struct {
		name        string
		old         []quota.Window
		gap, length time.Duration
		want        float64
	}{
		{"no observation", nil, 0, time.Minute, 2.5},
		{"long gap", window("week", 6, &reset), 4 * time.Minute, time.Minute, 2},
		{"short gap", window("week", 6, &reset), time.Minute, 4 * time.Minute, 0.5},
		{"rise exceeds change", window("week", 4, &reset), time.Minute, time.Minute, 0},
		{"changed reset", window("week", 6, &otherReset), time.Minute, time.Minute, 2.5},
		{"missing window", window("session", 6, &reset), time.Minute, time.Minute, 2.5},
		{"fractional rise", window("week", 7.25, &reset), 2 * time.Minute, time.Minute, 2.125},
		{"no rise", window("week", 8, &reset), time.Minute, time.Minute, 2.5},
		{"fall", window("week", 9, &reset), time.Minute, time.Minute, 2.5},
		{"no gap", window("week", 6, &reset), 0, time.Minute, 2.5},
		{"no elapsed work", window("week", 6, &reset), time.Minute, 0, 2.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := &core.PlanReading{Provider: "openai", ObservedAt: at, Windows: window("week", 8, &reset)}
			if tc.old != nil {
				start.Previous = &core.PlanObservation{ObservedAt: at.Add(-tc.gap), Windows: tc.old}
			}
			end := &core.PlanReading{Provider: start.Provider, ObservedAt: at.Add(tc.length), Windows: window("week", 10.5, &reset)}
			usage := core.ComparePlan(start, end)
			if len(usage) != 1 || len(usage[0].Windows) != 1 {
				t.Fatalf("missing comparison: %+v", usage)
			}
			got := usage[0].Windows[0].EstimatedUsedPercent
			if got == nil {
				t.Fatal("estimate absent")
			}
			if *got != tc.want {
				t.Fatalf("estimate=%g, want %g", *got, tc.want)
			}
		})
	}
}

func TestSubscriptionSwitchOnlyOnLoopAndBetweenSubscriptions(t *testing.T) {
	reset := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		loop  int
		from  core.Route
		reset *time.Time
		want  string
	}{
		{"known", 1, core.Route{Provider: provider.Anthropic, Auth: provider.OAuth}, &reset, "Claude는 15시까지 쉬고 ChatGPT로 이어가요"},
		{"unknown", 1, core.Route{Provider: provider.Anthropic, Auth: provider.OAuth}, nil, "ChatGPT로 이어가요"},
		{"legacy", 0, core.Route{Provider: provider.Anthropic, Auth: provider.OAuth}, &reset, ""},
		{"same subscription", 1, core.Route{Provider: provider.OpenAI, Auth: provider.OAuth}, nil, ""},
		{"not a subscription", 1, core.Route{Provider: provider.Anthropic, Auth: provider.APIKey}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := core.Route{Provider: provider.OpenAI, Auth: provider.OAuth}
			run := core.Run{State: core.Running, Request: core.Request{Provider: to.Provider, Auth: to.Auth, Loop: core.LoopRequest{Version: tc.loop}}}
			turn, _, _ := ConvertIn(Korean, journal(core.Event{Kind: "state", Run: &run}, core.Event{Kind: "context_route_changed", RouteChange: &core.RouteChange{From: tc.from, To: to, ResetsAt: tc.reset}}), nil, time.FixedZone("fixture", 9*3600))
			if (turn.Provider == "openai") != (tc.loop == 1) {
				t.Fatal(turn.Provider)
			}
			if tc.want == "" {
				if len(turn.Items) != 0 {
					t.Fatal(turn.Items)
				}
				return
			}
			if len(turn.Items) != 1 || turn.Items[0].Kind != p.ItemNotice || turn.Items[0].Detail.Notice.Kind != "route_switch" {
				t.Fatal(turn.Items)
			}
			d := turn.Items[0].Display
			if d.Done != tc.want {
				t.Fatal(d)
			}
			checkFixtureDisplay(t, d)
		})
	}
}
