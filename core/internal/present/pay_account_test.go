package present

import (
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestPayAccountStopOffersTheOtherOnlyWhenItCouldRun(t *testing.T) {
	for _, other := range []bool{false, true} {
		stop := &core.PlanLimitStopError{Slot: "work", StopAt: 5, Until: &routeReset, Other: other,
			Routes: []core.PlanRouteLeft{{Role: "primary", Provider: "openai", Auth: "oauth", Model: "fixture", LeftPercent: routeLeft(3), ResetAt: &routeReset}}}
		want := []string{"wait_for_reset", "change_plan"}
		if other {
			want = []string{"wait_for_reset", "use_other", "change_plan"}
		}
		if r := AdmissionRouteReport(stop); r == nil || r.Why != "plan_stopped" || r.Asked != "openai" || !slices.Equal(r.Choices, want) {
			t.Fatalf("other=%t: %+v", other, r)
		}
	}
}

func TestPayAccountNoticeNamesAnotherAccountOnTheSameSubscription(t *testing.T) {
	to := core.Route{Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture"}
	for _, changed := range []bool{false, true} {
		run := core.Run{State: core.Running, Request: core.Request{Provider: to.Provider, Auth: to.Auth, Loop: core.LoopRequest{Version: 1}}}
		turn, _, _ := ConvertIn(English, journal(core.Event{Kind: "state", Run: &run},
			core.Event{Kind: "context_route_changed", RouteChange: &core.RouteChange{From: to, To: to, AccountChanged: changed}}), nil, time.UTC)
		notices := 0
		for _, i := range turn.Items {
			if i.Kind == p.ItemNotice && i.Detail != nil && i.Detail.Notice != nil && i.Detail.Notice.Kind == "route_switch" && i.Detail.Notice.Provider == "openai" {
				notices++
			}
		}
		if want := map[bool]int{false: 0, true: 1}[changed]; notices != want || len(turn.Items) != want {
			t.Fatalf("account changed=%t: %d notices in %+v", changed, notices, turn.Items)
		}
	}
}
