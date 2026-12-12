package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

type Ports struct {
	OnDevelopmentPage func() bool
	PageRevision      func(context.Context) string
	PreToolUse        func(context.Context, provider.ToolCall) (hooks.Outcome, error)
	PermissionRequest func(context.Context, provider.ToolCall) (hooks.Outcome, error)
	PostToolUse       func(context.Context, provider.ToolCall, string, error) (hooks.Outcome, error)
	Validate          func(provider.ToolCall) error
	WorkspaceGrant    func(name string) registry.Grant
	Replacement       func(provider.ToolCall) (*tools.Replacement, error)
	CheckGoal         func() error
	Assess            func(context.Context, provider.ToolCall) tools.Assessment
	ConfirmWork       func(context.Context, provider.ToolCall, registry.Grant) error
	ResolveTarget     func(context.Context, provider.ToolCall) (context.Context, tools.Assessment, error)
	RecordActions     func(actions []tools.Action, callID, handling string) error
	AwaitApproval     func(context.Context, provider.ToolCall, *tools.Danger) error
	CheckRules        func(context.Context, provider.ToolCall, registry.Grant) error
	Claim             func() (release func(), err error)
	PrepareCommand    func(context.Context, provider.ToolCall) (context.Context, provider.ToolCall, error)
	Run               func(context.Context, provider.ToolCall) (string, error)
}

type Gate struct {
	Ports             Ports
	BindConfirmations bool
	batchReview       bool
	batchUnbound      bool
	workspace         string
	prepare           func(context.Context, provider.ToolCall) (*Confirmation, error)
	Pre               func(json.RawMessage) json.RawMessage
	Post              func(provider.ToolCall, string, error)
}

type Result struct {
	Call             provider.ToolCall
	Output, Feedback string
	Attempted        bool
}

func (r Result) ModelOutput() string {
	if r.Feedback == "" {
		return r.Output
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(r.Output), &fields) == nil && fields != nil {
		fields["hook_feedback"], _ = json.Marshal(r.Feedback)
		data, _ := json.Marshal(fields)
		return string(data)
	}
	return r.Output + "\n" + r.Feedback
}

func (g Gate) Invoke(ctx context.Context, policy Policy, call provider.ToolCall) (Result, error) {
	r := Result{Call: call}
	var err error
	r.Output, err = g.invoke(ctx, policy, &r)
	var refusal *outsideRefusal
	if errors.Is(err, tools.ErrSubscriptionPurchase) {
		err = &outsideRefusal{"not_available", tools.Action{Class: "subscription_purchase"}}
	}
	if errors.As(err, &refusal) {
		r.Output, err = refused(refusal.kind, refusal.action, refusal)
	}
	return r, err
}

func (g Gate) invoke(ctx context.Context, policy Policy, result *Result) (string, error) {
	call := result.Call
	if call.MalformedArguments != nil {
		return "", fmt.Errorf("%w: not valid JSON", tools.ErrArguments)
	}
	if g.unavailable(policy, call.Name) {
		return unavailable(call.Name)
	}
	if g.Pre != nil {
		call.Arguments = g.Pre(call.Arguments)
	}
	result.Call = call
	var hook hooks.Outcome
	if g.Ports.PreToolUse != nil {
		if !json.Valid(call.Arguments) {
			return "", fmt.Errorf("%w: not valid JSON", tools.ErrArguments)
		}
		var err error
		hook, err = g.Ports.PreToolUse(ctx, call)
		if err != nil {
			return "", err
		}
		if hook.Decision == hooks.Deny {
			return "", fmt.Errorf("%w: PreToolUse refused: %s", tools.ErrPermission, hook.Reason)
		}
		if hook.UpdatedInput != nil {
			call.Arguments = hook.UpdatedInput
			result.Call = call
		}
	}
	base := ctx
	var changed bool
	var confirmation *Confirmation
again:
	ctx = base
	confirmation = nil
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := g.Ports.Validate(call); err != nil {
		return "", err
	}
	grant := g.Ports.WorkspaceGrant(call.Name)
	effect, granted := grant != registry.NoGrant, grant.Allows(policy.AllowWrite, policy.AllowExec)
	if effect {
		if err := g.Ports.CheckGoal(); err != nil {
			return "", err
		}
	}
	if !effect || granted {
		if g.Ports.ConfirmWork != nil {
			if err := g.Ports.ConfirmWork(ctx, call, grant); err != nil {
				return "", err
			}
		}
		resolved, assessment, err := g.assess(ctx, call)
		if err != nil {
			return "", err
		}
		ctx = resolved
		handling, danger := policy.decide(effect, assessment)
		confirmation, err = g.confirmation(ctx, call, assessment)
		if err != nil {
			return "", err
		}
		if changed && confirmation == nil {
			return "", ErrTargetChanged
		}
		if confirmation != nil && confirmation.replacement != nil && (!confirmation.replacement.Ordinary || changed) {
			action, _ := confirmation.replacement.Confirmation()
			assessment.Actions = append(assessment.Actions, action)
			confirmation.owned = false
		}
		ownerConfirmation := danger != nil && (policy.ApprovalPolicy == "guarded" && danger.Class == "computer_irreversible" || tools.OwnerOnly(danger.Class))
		switch hook.Decision {
		case hooks.Ask:
			handling = "ask"
			danger = assessment.Danger()
			if policy.Unattended || policy.AgentClient {
				handling = "refuse"
			}
		case hooks.Allow:
			if handling == "ask" && !ownerConfirmation {
				handling = "run"
			}
		}
		if confirmation != nil && !confirmation.owned {
			handling, danger, ownerConfirmation = "ask", &confirmation.Danger, true
			reviewable := policy.DeclaredRoot && ReviewableFileEffect(call.Name, danger.Class) || call.Name == "file_batch" && g.batchReview
			if policy.AgentClient || policy.Child || call.Name == "file_batch" && g.batchUnbound || policy.Unattended && (hook.Decision == hooks.Ask || !reviewable) {
				handling = "refuse"
			}
		}
		var permission hooks.Outcome
		if handling == "ask" && g.Ports.PermissionRequest != nil {
			var err error
			if permission, err = g.Ports.PermissionRequest(ctx, call); err != nil {
				return "", err
			}
			switch permission.Decision {
			case hooks.Allow:
				if !ownerConfirmation {
					handling = "run"
				}
			case hooks.Deny:
				handling = "refuse"
			}
		}
		if err := g.Ports.RecordActions(assessment.Actions, call.ID, handling); err != nil {
			return "", err
		}
		switch handling {
		case "refuse":
			if permission.Decision == hooks.Deny {
				return "", fmt.Errorf("%w: PermissionRequest refused: %s", tools.ErrPermission, permission.Reason)
			}
			if hook.Decision == hooks.Ask {
				return refused("needs_owner", tools.Action{Class: "hook_ask", Summary: hook.Reason}, fmt.Errorf("%w: needs_owner: %s", tools.ErrPermission, hook.Reason))
			}
			return refused("needs_owner", danger.Action, fmt.Errorf("%w: %s waits for the owner, and no one attends this work to decide. "+
				"This needs the owner; do not try another way.", tools.ErrPermission, danger.Summary))
		case "ask":
			awaitCtx := ctx
			if confirmation != nil && !confirmation.owned {
				awaitCtx = context.WithValue(awaitCtx, confirmationKey{}, confirmation)
			}
			if err := g.Ports.AwaitApproval(awaitCtx, call, danger); err != nil {
				if confirmation != nil && errors.Is(err, ErrTargetChanged) {
					changed = true
					goto again
				}
				return "", err
			}
		}
		if confirmation == nil && danger != nil && (handling == "ask" || permission.Decision == hooks.Allow) {
			_, now, err := g.assess(ctx, call)
			if err != nil {
				return "", err
			}
			if !now.Same(assessment) {
				changed := tools.Action{Class: danger.Class}
				if current := now.Danger(); current != nil {
					changed.Targets = current.Targets
				}
				return refused("approval_target_changed", changed, fmt.Errorf("%w: what this call acts on changed after the decision, "+
					"so nothing ran. Make the call again if it is still needed; it asks again.", tools.ErrPermission))
			}
		}
		if g.Ports.CheckRules != nil {
			if err := g.Ports.CheckRules(ctx, call, grant); err != nil {
				return "", err
			}
		}
	}
	if g.unavailable(policy, call.Name) {
		return unavailable(call.Name)
	}
	out, attempted, err := g.run(ctx, call, effect, granted, confirmation)
	if !attempted && errors.Is(err, ErrTargetChanged) {
		changed = true
		goto again
	}
	result.Attempted = attempted
	if attempted && g.Post != nil {
		g.Post(call, out, err)
	}
	if attempted && g.Ports.PostToolUse != nil {
		post, postErr := g.Ports.PostToolUse(ctx, call, out, err)
		if postErr != nil {
			return out, errors.Join(err, postErr)
		}
		result.Feedback = post.AdditionalContext
		if post.Decision == hooks.Deny {
			if result.Feedback != "" {
				result.Feedback += "\n"
			}
			result.Feedback += "PostToolUse blocked: " + post.Reason
		}
	}
	return out, err
}

func (g Gate) unavailable(p Policy, name string) bool {
	if !p.Unattended && !p.AgentClient {
		return false
	}
	switch name {
	case "computer_apps", "computer_observe", "computer_act", "browser_handoff", "browser_signins", "show_in_browser":
		return true
	case "browser_act":
		return g.Ports.OnDevelopmentPage == nil || !g.Ports.OnDevelopmentPage()
	}
	return false
}

func unavailable(name string) (string, error) {
	return refused("not_available", tools.Action{Class: name}, tools.ErrPermission)
}

func (g Gate) assess(ctx context.Context, call provider.ToolCall) (context.Context, tools.Assessment, error) {
	a := g.Ports.Assess(ctx, call)
	if g.Ports.ResolveTarget != nil {
		resolved, live, err := g.Ports.ResolveTarget(ctx, call)
		if err != nil {
			return resolved, a, err
		}
		ctx = resolved
		a.Actions = append(a.Actions, live.Actions...)
	}
	if g.BindConfirmations {
		return ctx, a, outsideBoundary(call.Name, a)
	}
	return ctx, a, nil
}

func (g Gate) run(ctx context.Context, call provider.ToolCall, effect, granted bool, confirmation *Confirmation) (string, bool, error) {
	if effect {
		release, err := g.Ports.Claim()
		if err != nil {
			return "", false, err
		}
		defer release()
	}
	if call.Name == "run_command" && g.Ports.PrepareCommand != nil {
		var err error
		ctx, call, err = g.Ports.PrepareCommand(ctx, call)
		if err != nil {
			return "", false, err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if effect && !granted {
		return "", false, tools.ErrPermission
	}
	if confirmation != nil {
		if err := confirmation.Check(ctx); err != nil {
			return "", false, err
		}
		if confirmation.replacement != nil {
			ctx = confirmation.replacement.Bind(ctx)
		}
		if confirmation.command != nil {
			ctx = confirmation.command.Bind(ctx, confirmation.Danger.Targets)
		}
		if confirmation.apply != nil {
			out, err := confirmation.apply(ctx)
			return out, true, err
		}
	}
	out, err := g.Ports.Run(ctx, call)
	if confirmation != nil && confirmation.replacement != nil && errors.Is(err, tools.ErrReplacementChanged) {
		return "", false, ErrTargetChanged
	}
	return out, true, err
}

func refused(code string, action tools.Action, reason error) (string, error) {
	targets := action.Targets
	if targets == nil {
		targets = []tools.ActionTarget{}
	}
	data, err := json.Marshal(struct {
		Refused string               `json:"refused"`
		Class   string               `json:"class"`
		Summary string               `json:"summary,omitempty"`
		Targets []tools.ActionTarget `json:"targets"`
	}{code, action.Class, action.Summary, targets})
	return string(data), errors.Join(reason, err)
}
