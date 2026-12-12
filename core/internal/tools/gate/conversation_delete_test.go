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

func TestConversationDeleteAsksOnceUnderEveryPolicy(t *testing.T) {
	deletion := []tools.Action{{Class: tools.ConversationDelete, Summary: "Delete", Targets: []tools.ActionTarget{{Kind: "conversation", Value: "c1"}}}}
	allow := func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
		return hooks.Outcome{Decision: hooks.Allow}, nil
	}
	errDenied := errors.New("denied")
	for _, tc := range []struct {
		name            string
		policy          Policy
		pre, permission bool
		deny            bool
		handling        string
	}{
		{"no policy", Policy{}, false, false, false, "ask"},
		{"granted", Policy{ApprovalPolicy: "granted"}, false, false, false, "ask"},
		{"ask", Policy{ApprovalPolicy: "ask"}, false, false, false, "ask"},
		{"guarded", Policy{ApprovalPolicy: "guarded"}, false, false, false, "ask"},
		{"hook allow", Policy{}, true, false, false, "ask"},
		{"permission allow", Policy{ApprovalPolicy: "guarded"}, false, true, false, "ask"},
		{"denied", Policy{ApprovalPolicy: "guarded"}, false, false, true, "ask"},
		{"unattended", Policy{Unattended: true}, false, false, false, "refuse"},
		{"agent client", Policy{AgentClient: true}, false, false, false, "refuse"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var handling string
			var waits, runs int
			g := Gate{Ports: Ports{
				Validate:       func(provider.ToolCall) error { return nil },
				WorkspaceGrant: func(string) registry.Grant { return registry.NoGrant },
				CheckGoal:      func() error { return nil },
				Assess: func(context.Context, provider.ToolCall) tools.Assessment {
					return tools.Assessment{Actions: deletion}
				},
				RecordActions: func(_ []tools.Action, _, h string) error { handling = h; return nil },
				AwaitApproval: func(_ context.Context, _ provider.ToolCall, d *tools.Danger) error {
					waits++
					if d == nil || d.Class != tools.ConversationDelete {
						t.Errorf("asked with %+v", d)
					}
					if tc.deny {
						return errDenied
					}
					return nil
				},
				Run: func(context.Context, provider.ToolCall) (string, error) { runs++; return "deleted", nil },
			}}
			if tc.pre {
				g.Ports.PreToolUse = allow
			}
			if tc.permission {
				g.Ports.PermissionRequest = allow
			}
			r, err := g.Invoke(t.Context(), tc.policy, provider.ToolCall{ID: "delete", Name: "remove_conversation", Arguments: json.RawMessage(`{}`)})
			wantWaits, wantRuns := 1, 1
			switch {
			case tc.handling == "refuse":
				wantWaits, wantRuns = 0, 0
				var refused struct{ Refused, Class string }
				if !errors.Is(err, tools.ErrPermission) || json.Unmarshal([]byte(r.Output), &refused) != nil ||
					refused.Refused != "needs_owner" || refused.Class != tools.ConversationDelete {
					t.Fatalf("refusal: %q %v", r.Output, err)
				}
			case tc.deny:
				wantRuns = 0
				if !errors.Is(err, errDenied) {
					t.Fatalf("denied: %v", err)
				}
			case err != nil:
				t.Fatal(err)
			}
			if handling != tc.handling || waits != wantWaits || runs != wantRuns {
				t.Fatalf("handling %q, waits %d, runs %d", handling, waits, runs)
			}
		})
	}
}
