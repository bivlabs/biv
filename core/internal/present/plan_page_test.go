package present

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func planPageTurn(lang Lang, args string) p.Turn {
	run := core.Run{State: core.Running, Request: core.Request{Provider: provider.OpenAI, Auth: provider.OAuth, Loop: core.LoopRequest{Version: 1}}}
	call := provider.ToolCall{ID: "call-plan", Name: "show_plan_page", Arguments: json.RawMessage(args)}
	turn, _, _ := ConvertIn(lang, journal(core.Event{Kind: "state", Run: &run}, core.Event{Kind: "tool_started", ToolCall: &call},
		core.Event{Kind: "message", Message: &provider.Message{Role: provider.ToolRole, ToolCallID: call.ID, Content: `{}`}}), nil, time.UTC)
	return turn
}

func TestPlanPageNoticeComesFromTheToolCall(t *testing.T) {
	for _, lang := range []Lang{English, Korean} {
		turn := planPageTurn(lang, `{"provider":"openai"}`)
		if len(turn.Items) != 1 || turn.Items[0].Kind != p.ItemNotice || turn.Items[0].State != p.ItemCompleted {
			t.Fatalf("%s: items %+v", lang, turn.Items)
		}
		page := turn.Items[0].Detail.PlanPage
		if page == nil || turn.Items[0].Detail.Notice != nil || page.Provider != "openai" || page.Address != provider.ChatGPTPlanPage {
			t.Fatalf("%s: plan page %+v", lang, page)
		}
		if d := turn.Items[0].Display; !strings.Contains(d.Done, provider.ChatGPTPlanPage) || !strings.Contains(d.Done, "ChatGPT") {
			t.Fatalf("%s: older screens get %+v", lang, d)
		}
		checkFixtureDisplay(t, turn.Items[0].Display)
	}
	if turn := planPageTurn(English, `{"provider":"other"}`); len(turn.Items) != 0 {
		t.Fatalf("an unknown subscription got %+v", turn.Items)
	}
}

func TestRouteSwitchNoticeCarriesTheNewSubscriptionAndReason(t *testing.T) {
	to := core.Route{Provider: provider.OpenAI, Auth: provider.OAuth}
	from := core.Route{Provider: provider.Anthropic, Auth: provider.OAuth}
	for _, reason := range []string{"limit", "asked", ""} {
		run := core.Run{State: core.Running, Request: core.Request{Provider: to.Provider, Auth: to.Auth, Loop: core.LoopRequest{Version: 1}}}
		turn, _, _ := ConvertIn(English, journal(core.Event{Kind: "state", Run: &run},
			core.Event{Kind: "context_route_changed", RouteChange: &core.RouteChange{From: from, To: to, Reason: reason}}), nil, time.UTC)
		if len(turn.Items) != 1 {
			t.Fatalf("%q: items %+v", reason, turn.Items)
		}
		if n := turn.Items[0].Detail.Notice; n.Kind != "route_switch" || n.Provider != "openai" || n.Reason != reason {
			t.Fatalf("%q: notice %+v", reason, n)
		}
	}
}
