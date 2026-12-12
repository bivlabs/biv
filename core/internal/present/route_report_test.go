package present

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/turnpolicy"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

var routeReset = time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)

func routeLeft(v float64) *float64 { return &v }

func routeTurn(req core.Request, end core.State, failure *core.RunFailure, between ...core.Event) (*Run, protocol.Turn) {
	req.Auth, req.Loop = provider.OAuth, core.LoopRequest{Version: 1}
	if req.Provider == "" {
		req.Provider = provider.OpenAI
	}
	req.Model = "fixture"
	running := core.Run{State: core.Running, Request: req}
	ended := core.Run{State: end, Request: req, Failure: failure}
	events := append([]core.Event{{Kind: "state", Run: &running}}, between...)
	events = journal(append(events, core.Event{Kind: "state", Run: &ended})...)
	p := NewRunIn(English, nil, time.UTC)
	for _, e := range events {
		p.Apply(e)
	}
	return p, p.turn
}

func routeItem(t *testing.T, turn protocol.Turn) *protocol.RouteReport {
	t.Helper()
	var found *protocol.RouteReport
	seen := map[protocol.ItemID]bool{}
	for _, i := range turn.Items {
		if seen[i.ID] {
			t.Fatalf("item %s twice", i.ID)
		}
		seen[i.ID] = true
		if i.Detail != nil && i.Detail.Route != nil {
			if found != nil || i.Kind != protocol.ItemNotice || i.State != protocol.ItemCompleted || i.Display.Title == "" {
				t.Fatalf("route item %+v", i)
			}
			checkFixtureDisplay(t, i.Display)
			found = i.Detail.Route
		}
	}
	return found
}

func routeRetriedEvent() core.Event {
	return core.Event{Kind: "model_recovery", Recovery: &core.RecoveryDecision{Action: "retry"}}
}

func TestRouteReportRetryThatSucceededStaysQuiet(t *testing.T) {
	p, turn := routeTurn(core.Request{}, core.Completed, nil, routeRetriedEvent())
	if r := routeItem(t, turn); r != nil {
		t.Fatalf("a retry that succeeded drew %+v", r)
	}
	r := RouteOf(p)
	if r == nil || r.Why != "retried" || r.Retries != 1 || r.Asked != "openai" || r.Ran != "openai" || len(r.Choices) != 0 || !RouteQuiet(*r) {
		t.Fatalf("report %+v", r)
	}
}

func TestRouteReportRetryThatRanOutOffersItsChoices(t *testing.T) {
	choice := &core.ModelChoice{Slot: "default", Candidate: "primary", Reason: "primary", PrimaryLeft: routeLeft(60), FallbackLeft: routeLeft(40)}
	for _, safe := range []bool{false, true} {
		failure := &core.RunFailure{RetrySafe: safe, Transient: true, FailureReason: "overloaded", NextChoices: []turnpolicy.NextChoice{turnpolicy.RetryLater}}
		p, turn := routeTurn(core.Request{ModelSlot: "default", ModelChoice: choice}, core.Failed, failure, routeRetriedEvent())
		want := protocol.RouteReport{Asked: "openai", Model: "fixture", Why: "retried", Retries: 1, Choices: []string{"use_other", "try_later"}}
		if r := RouteOf(p); r == nil || r.Ran != "" || !slices.Equal(r.Choices, want.Choices) {
			t.Fatalf("safe=%v report %+v", safe, r)
		}
		shown := routeItem(t, turn)
		if safe {
			want.Choices = []string{"use_other"}
		}
		if shown == nil || shown.Why != want.Why || shown.Asked != want.Asked || shown.Ran != "" || !slices.Equal(shown.Choices, want.Choices) {
			t.Fatalf("safe=%v shown %+v", safe, shown)
		}
	}
	failure := &core.RunFailure{Transient: true, NextChoices: []turnpolicy.NextChoice{turnpolicy.RetryLater}}
	if r := RouteOf(routeFirst(routeTurn(core.Request{}, core.Failed, failure, routeRetriedEvent()))); r == nil || !slices.Equal(r.Choices, []string{"try_later"}) {
		t.Fatalf("report %+v", r)
	}
}

func routeFirst(p *Run, _ protocol.Turn) *Run { return p }

func TestRouteReportPlanLineSwitch(t *testing.T) {
	choice := &core.ModelChoice{Slot: "default", Candidate: "fallback", Reason: "primary_low", PrimaryLeft: routeLeft(5), FallbackLeft: routeLeft(70)}
	req := core.Request{Provider: provider.Anthropic, ModelSlot: "default", ModelChoice: choice}
	_, turn := routeTurn(req, core.Completed, nil)
	if r := routeItem(t, turn); r == nil || r.Why != "plan_low" || r.Asked != "openai" || r.Ran != "anthropic" || len(r.Choices) != 0 {
		t.Fatalf("first turn %+v", r)
	}
	change := core.Event{Kind: "context_route_changed", RouteChange: &core.RouteChange{Reason: "limit", ResetsAt: &routeReset,
		From: core.Route{Provider: provider.OpenAI, Auth: provider.OAuth}, To: core.Route{Provider: provider.Anthropic, Auth: provider.OAuth}}}
	p, turn := routeTurn(req, core.Completed, nil, change)
	if r := routeItem(t, turn); r != nil {
		t.Fatalf("the route line was repeated: %+v", r)
	}
	if r := RouteOf(p); r == nil || r.Why != "plan_low" || r.ResetAt == nil || !r.ResetAt.Equal(routeReset) {
		t.Fatalf("report %+v", r)
	}
}

func TestRouteReportPlanStopEndsWithItsReset(t *testing.T) {
	for _, reset := range []*time.Time{&routeReset, nil} {
		failure := &core.RunFailure{FailureReason: "plan_window_used", Outcome: "limit", ResetAt: reset}
		_, turn := routeTurn(core.Request{}, core.Failed, failure)
		r := routeItem(t, turn)
		want := []string{"change_plan"}
		if reset != nil {
			want = []string{"wait_for_reset", "change_plan"}
		}
		if r == nil || r.Why != "plan_stopped" || r.Ran != "" || (r.ResetAt == nil) != (reset == nil) || !slices.Equal(r.Choices, want) {
			t.Fatalf("reset=%v report %+v", reset, r)
		}
	}
	later := routeReset.Add(time.Hour)
	choice := &core.ModelChoice{Candidate: "fallback", Reason: "primary_stopped"}
	failure := &core.RunFailure{FailureReason: "plan_window_used", ResetAt: &later}
	change := core.Event{Kind: "context_route_changed", RouteChange: &core.RouteChange{Reason: "limit", ResetsAt: &routeReset,
		From: core.Route{Provider: provider.OpenAI, Auth: provider.OAuth}, To: core.Route{Provider: provider.Anthropic, Auth: provider.OAuth}}}
	_, turn := routeTurn(core.Request{Provider: provider.Anthropic, ModelChoice: choice}, core.Failed, failure, change)
	if r := routeItem(t, turn); r == nil || r.Why != "both_stopped" || r.Asked != "openai" || r.ResetAt == nil || !r.ResetAt.Equal(routeReset) {
		t.Fatalf("both stopped %+v", r)
	}
}

func TestRouteReportPlainRunsShowNothing(t *testing.T) {
	cases := map[string]func() (*Run, protocol.Turn){
		"plain": func() (*Run, protocol.Turn) { return routeTurn(core.Request{}, core.Completed, nil) },
		"asked": func() (*Run, protocol.Turn) { return routeTurn(core.Request{RouteAsked: true}, core.Completed, nil) },
		"other fail": func() (*Run, protocol.Turn) {
			return routeTurn(core.Request{}, core.Failed, &core.RunFailure{FailureReason: "bad_request"})
		},
	}
	for name, run := range cases {
		p, turn := run()
		if RouteOf(p) != nil || routeItem(t, turn) != nil {
			t.Fatalf("%s: %+v", name, RouteOf(p))
		}
	}
	req := core.Request{Provider: provider.OpenAI, Auth: provider.OAuth}
	running, ended := core.Run{State: core.Running, Request: req}, core.Run{State: core.Completed, Request: req}
	p := NewRunIn(English, nil, time.UTC)
	for _, e := range journal(core.Event{Kind: "state", Run: &running}, routeRetriedEvent(), core.Event{Kind: "state", Run: &ended}) {
		p.Apply(e)
	}
	if RouteOf(p) != nil || len(p.turn.Items) != 0 {
		t.Fatalf("legacy turn %+v", p.turn.Items)
	}
}

func TestAdmissionRouteReport(t *testing.T) {
	later := routeReset.Add(2 * time.Hour)
	both := &core.PlanLimitStopError{Slot: "default", Until: &later, Routes: []core.PlanRouteLeft{
		{Role: "primary", Provider: "openai", Auth: "oauth", ResetAt: &later},
		{Role: "fallback", Provider: "anthropic", Auth: "oauth", ResetAt: &routeReset},
	}}
	r := AdmissionRouteReport(both)
	if r == nil || r.Why != "both_stopped" || r.Asked != "openai" || r.Ran != "" || r.ResetAt == nil || !r.ResetAt.Equal(routeReset) ||
		!slices.Equal(r.Choices, []string{"wait_for_reset", "change_plan"}) || r.ResetAt == both.Routes[1].ResetAt {
		t.Fatalf("both stopped %+v", r)
	}
	unknown := &core.PlanLimitStopError{Routes: []core.PlanRouteLeft{{Role: "primary", Provider: "anthropic"}, {Role: "fallback", Provider: "openai"}}}
	if r := AdmissionRouteReport(unknown); r == nil || r.ResetAt != nil || !slices.Equal(r.Choices, []string{"change_plan"}) {
		t.Fatalf("no reset %+v", r)
	}
	signedOut := &core.PlanLimitStopError{Routes: []core.PlanRouteLeft{{Role: "fallback", Provider: "anthropic", ResetAt: &routeReset}}}
	if r := AdmissionRouteReport(signedOut); r == nil || r.Why != "signed_out" || r.Asked != "openai" || !slices.Equal(r.Choices, []string{"sign_in", "wait_for_reset", "change_plan"}) {
		t.Fatalf("primary signed out %+v", r)
	}
	off := &core.SlotUnavailableError{SlotUnavailable: core.SlotUnavailable{Routes: []core.SlotRouteOff{{Role: "primary", Provider: "anthropic"}}}}
	if r := AdmissionRouteReport(off); r == nil || r.Why != "signed_out" || r.Asked != "anthropic" || !slices.Equal(r.Choices, []string{"sign_in"}) {
		t.Fatalf("slot unavailable %+v", r)
	}
	if AdmissionRouteReport(errors.New("other")) != nil {
		t.Fatal("an unrelated refusal got a report")
	}
}

func TestRouteReportWordsCoverEveryStory(t *testing.T) {
	all := []string{"wait_for_reset", "use_other", "sign_in", "change_plan", "try_later"}
	for _, lang := range []Lang{English, Korean} {
		for _, why := range []string{"retried", "plan_low", "plan_stopped", "signed_out", "both_stopped"} {
			for _, ran := range []string{"", "anthropic"} {
				r := protocol.RouteReport{Asked: "openai", Ran: ran, Model: "a-long-fixture-model-name", Why: why, Retries: 2, ResetAt: &routeReset, Choices: all}
				said, choices := RouteReportWords(lang, time.UTC, routeReset, r)
				if said == "" || len(choices) != len(all) || slices.Contains(choices, "") {
					t.Fatalf("%s %s ran=%q: %q %q", lang, why, ran, said, choices)
				}
				d := RouteReportDisplay(lang, time.UTC, routeReset, r)
				checkFixtureDisplay(t, d)
				if d.Title == "" || d.Summary == "" || d.Next == "" {
					t.Fatalf("%s %s: %+v", lang, why, d)
				}
				r.Choices = nil
				if _, choices := RouteReportWords(lang, time.UTC, routeReset, r); len(choices) != 0 {
					t.Fatalf("%s %s: choices without any: %q", lang, why, choices)
				}
			}
		}
	}
}
