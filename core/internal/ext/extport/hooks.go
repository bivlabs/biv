package extport

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/gate"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

type Hooks interface {
	ResolveHooks(ctx context.Context, dataDir string, scope Scope) ([]hooks.Hook, error)
}

type RunHooks struct {
	set   []hooks.Hook
	scope Scope
	env   []string
	child bool
	end   sync.Once
}

func EndSessions(ctx context.Context, heads []*RunHooks, reason string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, h := range heads {
		if h.Has(hooks.SessionEnd) {
			wg.Go(func() {
				h.end.Do(func() {
					h.Fire(ctx, hooks.Input{Event: hooks.SessionEnd, Reason: reason})
				})
			})
		}
	}
	wg.Wait()
}

func BindHooks(set []hooks.Hook, scope Scope, path *string, child bool) *RunHooks {
	if len(set) == 0 {
		return nil
	}
	h := &RunHooks{set: set, scope: scope, child: child}
	for _, key := range []string{"PATH", "HOME", "USER", "LANG", "LC_CTYPE", "TMPDIR", "SHELL"} {
		v, ok := os.LookupEnv(key)
		if key == "PATH" && path != nil {
			v, ok = *path, true
		}
		if ok {
			h.env = append(h.env, key+"="+v)
		}
	}
	return h
}

func (h *RunHooks) Has(event hooks.Event) bool {
	return h != nil && (!h.child || event == hooks.PreToolUse) && slices.ContainsFunc(h.set, func(v hooks.Hook) bool { return v.Event == event })
}

func (h *RunHooks) Fire(ctx context.Context, in hooks.Input) (hooks.Outcome, error) {
	if !h.Has(in.Event) {
		return hooks.Outcome{}, nil
	}
	in.SessionID, in.CWD = h.scope.Thread, h.scope.Workspace
	out, err := hooks.Run(ctx, h.set, in, h.env)
	if err != nil {
		return hooks.Outcome{}, err
	}
	report := func(event, text string) error {
		return h.scope.Notice(protocol.ExtensionNotice{Event: event, Hook: string(in.Event), Tool: in.ToolName, CallID: in.ToolUseID}, text)
	}
	for _, d := range out.Notices {
		event := "hook_failed"
		if d.TimedOut {
			event = "hook_timeout"
		}
		if err := report(event, d.Text); err != nil {
			return hooks.Outcome{}, err
		}
	}
	if out.SystemMessage != "" {
		if err := report("message", out.SystemMessage); err != nil {
			return hooks.Outcome{}, err
		}
	}
	switch in.Event {
	case hooks.PreToolUse, hooks.PermissionRequest, hooks.PostToolUse, hooks.UserPromptSubmit, hooks.Stop:
		if out.Decision == hooks.Deny || (out.Decision == hooks.Ask && (in.Event == hooks.PreToolUse || in.Event == hooks.PermissionRequest)) {
			event := "hook_blocked"
			if out.Decision == hooks.Ask {
				event = "hook_asked"
			}
			if err := report(event, out.Reason); err != nil {
				return hooks.Outcome{}, err
			}
		}
	}
	if h.child {
		out.UpdatedInput = nil
		if out.Decision != hooks.Ask && out.Decision != hooks.Deny {
			out.Decision, out.Reason = "", ""
		}
	}
	return out, ctx.Err()
}

func HookReason(out hooks.Outcome, fallback string) string {
	if strings.TrimSpace(out.Reason) != "" {
		return out.Reason
	}
	return fallback
}

func compactInput(event hooks.Event, reason string) hooks.Input {
	trigger := "auto"
	if reason == "requested" {
		trigger = "manual"
	}
	return hooks.Input{Event: event, Reason: reason, Trigger: trigger}
}

func (h *RunHooks) PreCompact(ctx context.Context, reason string) (string, error) {
	out, err := h.Fire(ctx, compactInput(hooks.PreCompact, reason))
	if err != nil || out.AdditionalContext == "" {
		return "", err
	}
	return "\n\n" + out.AdditionalContext, nil
}

func (h *RunHooks) PostCompact(ctx context.Context, reason string) error {
	_, err := h.Fire(ctx, compactInput(hooks.PostCompact, reason))
	return err
}

func (h *RunHooks) ToolGate(p *gate.Ports, b *registry.Bound[tools.Assessment]) {
	input := func(event hooks.Event, c provider.ToolCall) hooks.Input {
		in := hooks.Input{Event: event, ToolName: c.Name, ToolUseID: c.ID, ToolInput: c.Arguments}
		if op, err := b.Resolve(c.Name); err == nil {
			in.ToolSource = string(op.Source.Kind)
		}
		switch b.WorkspaceGrant(c.Name) {
		case registry.WriteGrant:
			in.ToolGrant = "write"
		case registry.ExecGrant:
			in.ToolGrant = "exec"
		default:
			in.ToolGrant = "none"
		}
		return in
	}
	if h.Has(hooks.PreToolUse) {
		p.PreToolUse = func(ctx context.Context, c provider.ToolCall) (hooks.Outcome, error) {
			return h.Fire(ctx, input(hooks.PreToolUse, c))
		}
	}
	if h.Has(hooks.PermissionRequest) {
		p.PermissionRequest = func(ctx context.Context, c provider.ToolCall) (hooks.Outcome, error) {
			return h.Fire(ctx, input(hooks.PermissionRequest, c))
		}
	}
	if h.Has(hooks.PostToolUse) {
		p.PostToolUse = func(ctx context.Context, c provider.ToolCall, output string, runErr error) (hooks.Outcome, error) {
			in := input(hooks.PostToolUse, c)
			var failure string
			if runErr != nil {
				failure = runErr.Error()
			}
			in.ToolResult, _ = json.Marshal(struct {
				Output string `json:"output"`
				Error  string `json:"error,omitempty"`
			}{output, failure})
			return h.Fire(ctx, in)
		}
	}
}
