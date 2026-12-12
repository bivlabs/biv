package present

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

func TestSpendLimitApprovalCard(t *testing.T) {
	for _, tc := range []struct {
		targets []tools.ActionTarget
		want    phrase
		line    string
	}{
		{[]tools.ActionTarget{{Kind: "service", Value: "notes"}, {Kind: "limit_from", Value: "0.50 USD"}, {Kind: "limit_to", Value: "5.00 USD"}}, spendRaise, `"notes" 0.50 USD → 5.00 USD`},
		{[]tools.ActionTarget{{Kind: "service", Value: "notes"}, {Kind: "limit_from", Value: "5.00 USD"}}, spendClear, `"notes" 5.00 USD`},
	} {
		r := core.ApprovalRequest{ID: "limit", SHA256: strings.Repeat("ab", 32), Workspace: "/work",
			ToolCall: provider.ToolCall{ID: "limit", Name: "set_spend_limit", Arguments: []byte(`{}`)},
			Danger:   &tools.Danger{Action: tools.Action{Class: tools.SpendLimitRaise, Targets: tc.targets}}}
		_, a := checked(t, English, journal(state(core.Running), core.Event{Kind: "approval_requested", Approval: &r}))
		if len(a) != 1 || a[0].Display.Title != en[tc.want].Title || a[0].Display.Summary != tc.line || a[0].Effect != protocol.EffectUnknown {
			t.Errorf("%v: %+v", tc.targets, a)
		}
	}
}

func TestSpendRefusedNoticeTitle(t *testing.T) {
	for outcome, want := range map[string]phrase{"over_limit": spendOver, "unmeasurable": spendUnmeasured} {
		got := extensionTitle(protocol.ExtensionNotice{Event: "spend_refused", Outcome: outcome})
		if got != want || en[got].Title == "" || ko[got].Title == "" {
			t.Errorf("%s: phrase %d, want %d", outcome, got, want)
		}
	}
}
