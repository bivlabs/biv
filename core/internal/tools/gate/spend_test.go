package gate

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

func TestSpendLimitRaiseAsksUnderEveryPolicy(t *testing.T) {
	raise := []tools.Action{{Class: tools.SpendLimitRaise, Summary: "Raise", Targets: []tools.ActionTarget{{Kind: "service", Value: "notes"}}}}
	allow := func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
		return hooks.Outcome{Decision: hooks.Allow}, nil
	}
	for _, tc := range []struct {
		name            string
		policy          Policy
		actions         []tools.Action
		pre, permission bool
		handling        string
	}{
		{"no policy", Policy{}, raise, false, false, "ask"},
		{"granted", Policy{ApprovalPolicy: "granted"}, raise, false, false, "ask"},
		{"ask", Policy{ApprovalPolicy: "ask"}, raise, false, false, "ask"},
		{"guarded", Policy{ApprovalPolicy: "guarded"}, raise, false, false, "ask"},
		{"hook allow", Policy{}, raise, true, false, "ask"},
		{"permission allow", Policy{ApprovalPolicy: "guarded"}, raise, false, true, "ask"},
		{"unattended", Policy{Unattended: true}, raise, false, false, "refuse"},
		{"unattended guarded", Policy{ApprovalPolicy: "guarded", Unattended: true}, raise, false, false, "refuse"},
		{"agent client", Policy{AgentClient: true}, raise, false, false, "refuse"},
		{"first or lower limit", Policy{ApprovalPolicy: "guarded"}, nil, false, false, "run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var handling string
			var waits, runs int
			g := Gate{Ports: Ports{
				Validate:       func(provider.ToolCall) error { return nil },
				WorkspaceGrant: func(string) registry.Grant { return registry.NoGrant },
				CheckGoal:      func() error { return nil },
				Assess: func(context.Context, provider.ToolCall) tools.Assessment {
					return tools.Assessment{Actions: tc.actions}
				},
				RecordActions: func(_ []tools.Action, _, h string) error { handling = h; return nil },
				AwaitApproval: func(_ context.Context, _ provider.ToolCall, d *tools.Danger) error {
					waits++
					if d == nil || d.Class != tools.SpendLimitRaise {
						t.Errorf("asked with %+v", d)
					}
					return nil
				},
				Run: func(context.Context, provider.ToolCall) (string, error) { runs++; return "set", nil },
			}}
			if tc.pre {
				g.Ports.PreToolUse = allow
			}
			if tc.permission {
				g.Ports.PermissionRequest = allow
			}
			r, err := g.Invoke(t.Context(), tc.policy, provider.ToolCall{ID: "limit", Name: "set_spend_limit", Arguments: json.RawMessage(`{}`)})
			wantWaits, wantRuns := 0, 1
			switch tc.handling {
			case "ask":
				wantWaits = 1
			case "refuse":
				wantRuns = 0
				var refused struct{ Refused, Class string }
				if !errors.Is(err, tools.ErrPermission) || json.Unmarshal([]byte(r.Output), &refused) != nil ||
					refused.Refused != "needs_owner" || refused.Class != tools.SpendLimitRaise {
					t.Fatalf("refusal: %q %v", r.Output, err)
				}
			}
			if handling != tc.handling || waits != wantWaits || runs != wantRuns || tc.handling != "refuse" && err != nil {
				t.Fatalf("handling %q, waits %d, runs %d, err %v", handling, waits, runs, err)
			}
		})
	}
}
