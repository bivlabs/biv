package gate

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

func TestProtectedBrowserRechecksPageRevision(t *testing.T) {
	revision := "1:1"
	approvals, effects := 0, 0
	g := Gate{BindConfirmations: true, Ports: Ports{
		PageRevision:   func(context.Context) string { return revision },
		Validate:       func(provider.ToolCall) error { return nil },
		WorkspaceGrant: func(string) registry.Grant { return registry.NoGrant },
		Assess: func(context.Context, provider.ToolCall) tools.Assessment {
			return tools.Assessment{Actions: []tools.Action{{Class: "browser_irreversible"}}}
		},
		RecordActions: func([]tools.Action, string, string) error { return nil },
		AwaitApproval: func(context.Context, provider.ToolCall, *tools.Danger) error {
			approvals++
			if approvals == 1 {
				revision = "2:1"
				return nil
			}
			return tools.ErrPermission
		},
		Run: func(context.Context, provider.ToolCall) (string, error) { effects++; return "", nil },
	}}
	_, err := g.Invoke(t.Context(), Policy{ApprovalPolicy: "guarded"}, provider.ToolCall{Name: "browser_act"})
	if !errors.Is(err, tools.ErrPermission) || approvals != 2 || effects != 0 {
		t.Fatalf("approvals=%d effects=%d err=%v", approvals, effects, err)
	}
}

func TestBrowserIrreversibleNeedsOwnerEveryTime(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	asks, runs := 0, 0
	g := Gate{Ports: Ports{
		Validate:       func(provider.ToolCall) error { return nil },
		WorkspaceGrant: func(string) registry.Grant { return registry.NoGrant },
		Assess: func(context.Context, provider.ToolCall) tools.Assessment {
			return tools.Assessment{Actions: []tools.Action{{Class: "browser_irreversible", Summary: "Post message"}}}
		},
		RecordActions: func([]tools.Action, string, string) error { return nil },
		AwaitApproval: func(_ context.Context, _ provider.ToolCall, d *tools.Danger) error {
			if Effect(d) != protocol.EffectIrreversible {
				t.Fatal(d)
			}
			asks++
			return nil
		},
		Run: func(context.Context, provider.ToolCall) (string, error) { runs++; return "done", nil },
	}}
	call := provider.ToolCall{Name: "browser_act"}
	p := Policy{ApprovalPolicy: "guarded"}
	for range 2 {
		if _, err := g.Invoke(ctx, p, call); err != nil {
			t.Fatal(err)
		}
	}
	p.Unattended = true
	r, err := g.Invoke(ctx, p, call)
	if !errors.Is(err, tools.ErrPermission) || !strings.Contains(r.Output, `"refused":"not_available"`) || asks != 2 || runs != 2 {
		t.Fatalf("result=%+v err=%v asks=%d runs=%d", r, err, asks, runs)
	}
}

func TestNeverAndNotAvailableBeatEveryGrant(t *testing.T) {
	var pre, permissions, approvals, effects int
	dev := false
	g := Gate{Ports: Ports{
		OnDevelopmentPage: func() bool { return dev },
		PreToolUse: func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
			pre++
			return hooks.Outcome{Decision: hooks.Allow}, nil
		},
		PermissionRequest: func(context.Context, provider.ToolCall) (hooks.Outcome, error) {
			permissions++
			return hooks.Outcome{Decision: hooks.Allow}, nil
		},
		Validate:       func(provider.ToolCall) error { return nil },
		WorkspaceGrant: func(string) registry.Grant { return registry.NoGrant },
		Assess: func(context.Context, provider.ToolCall) tools.Assessment {
			return tools.Assessment{Actions: []tools.Action{{Class: "mcp_destructive"}}}
		},
		RecordActions: func([]tools.Action, string, string) error { return nil },
		AwaitApproval: func(context.Context, provider.ToolCall, *tools.Danger) error { approvals++; return nil },
		Run:           func(context.Context, provider.ToolCall) (string, error) { effects++; return "", nil },
	}}
	call := provider.ToolCall{ID: "click", Name: "browser_act", Arguments: []byte(`{"action":"click","ref":"s1e3"}`)}
	p := Policy{Unattended: true, ApprovalPolicy: "granted", AllowWrite: true, AllowExec: true}
	for _, name := range []string{"browser_act", "computer_apps", "computer_observe", "computer_act", "browser_handoff", "show_in_browser"} {
		call.Name = name
		dev = name != "browser_act"
		for range 2 {
			out, err := g.Invoke(t.Context(), p, call)
			var reason struct{ Refused, Class string }
			if !errors.Is(err, tools.ErrPermission) || out.Attempted || json.Unmarshal([]byte(out.Output), &reason) != nil ||
				reason.Refused != "not_available" || reason.Class != name || pre != 0 || effects != 0 || approvals != 0 || permissions != 0 {
				t.Fatalf("%s: %+v err=%v hooks=%d/%d effects=%d approvals=%d", name, out, err, pre, permissions, effects, approvals)
			}
		}
	}
	call.Name, dev = "browser_act", true
	if out, err := g.Invoke(t.Context(), p, call); err != nil || !out.Attempted || effects != 1 || pre != 1 {
		t.Fatalf("dev page: %+v %v", out, err)
	}
	dev, p.Unattended, p.ApprovalPolicy = false, false, "ask"
	if out, err := g.Invoke(t.Context(), p, call); err != nil || !out.Attempted || effects != 2 || pre != 2 || approvals != 0 || permissions != 0 {
		t.Fatalf("attended ordinary allow: %+v %v", out, err)
	}
}
