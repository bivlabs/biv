package gate

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/registry"
)

const (
	PreviewRuns    = "runs"
	PreviewAsks    = "asks"
	PreviewRefused = "refused"
	PreviewAtRun   = "checked_when_run"
)

type PreviewStep struct {
	Step     int                  `json:"step"`
	Tool     string               `json:"tool"`
	Handling string               `json:"handling"`
	Reason   string               `json:"reason,omitempty"`
	Summary  string               `json:"summary,omitempty"`
	Targets  []tools.ActionTarget `json:"targets,omitempty"`
	More     int                  `json:"more,omitempty"`
}

type PreviewAnswer struct {
	Steps      []PreviewStep `json:"steps"`
	Asks       []int         `json:"asks"`
	Refused    []int         `json:"refused"`
	Hooks      bool          `json:"hooks"`
	NothingRan bool          `json:"nothing_ran"`
}

func Preview(ctx context.Context, g Gate, policy func(tool string) Policy, notOffered func(tool string) string, steps []provider.ToolCall) PreviewAnswer {
	answer := PreviewAnswer{Steps: make([]PreviewStep, 0, len(steps)), Asks: []int{}, Refused: []int{},
		Hooks: g.Ports.PreToolUse != nil || g.Ports.PermissionRequest != nil, NothingRan: true}
	for i, call := range steps {
		step := g.previewStep(ctx, policy(call.Name), notOffered, call)
		step.Step, step.Tool = i+1, call.Name
		switch step.Handling {
		case PreviewAsks:
			answer.Asks = append(answer.Asks, step.Step)
		case PreviewRefused:
			answer.Refused = append(answer.Refused, step.Step)
		}
		answer.Steps = append(answer.Steps, step)
	}
	return answer
}

func (g Gate) previewStep(ctx context.Context, p Policy, notOffered func(string) string, call provider.ToolCall) PreviewStep {
	if call.MalformedArguments != nil || !json.Valid(call.Arguments) {
		return previewRefusal("invalid_arguments", nil)
	}
	if g.unavailable(p, call.Name) {
		return previewRefusal("not_available", nil)
	}
	grant := g.Ports.WorkspaceGrant(call.Name)
	effect := grant != registry.NoGrant
	if effect && !grant.Allows(p.AllowWrite, p.AllowExec) {
		return previewRefusal("not_granted", nil)
	}
	if code := notOffered(call.Name); code != "" {
		return previewRefusal(code, nil)
	}
	if err := g.Ports.Validate(call); err != nil {
		return previewRefusal(previewCode(err), nil)
	}
	if effect {
		if err := g.Ports.CheckGoal(); err != nil {
			return previewRefusal("goal_stopped", nil)
		}
	}
	if call.Name == "computer_act" || call.Name == "browser_act" || call.Name == "file_batch" && g.BindConfirmations && g.prepare != nil {
		return PreviewStep{Handling: PreviewAtRun}
	}
	a := g.Ports.Assess(ctx, call)
	if g.BindConfirmations {
		if err := outsideBoundary(call.Name, a); err != nil {
			return previewRefusal("not_allowed", nil)
		}
	}
	handling, danger := p.decide(effect, a)
	confirm, err := g.previewConfirmation(call, a)
	if err != nil {
		return previewRefusal(previewCode(err), nil)
	}
	if confirm != nil {
		handling, danger = "ask", confirm
		reviewable := p.DeclaredRoot && ReviewableFileEffect(call.Name, danger.Class) || call.Name == "file_batch" && g.batchReview
		if p.AgentClient || p.Child || call.Name == "file_batch" && g.batchUnbound || p.Unattended && !reviewable {
			handling = "refuse"
		}
	}
	switch handling {
	case "refuse":
		return previewRefusal("needs_owner", danger)
	case "ask":
		step := PreviewStep{Handling: PreviewAsks, Reason: "every_change"}
		if danger != nil {
			step.Reason, step.Summary, step.Targets, step.More = danger.Class, danger.Summary, danger.Targets, danger.More
		}
		return step
	}
	step := PreviewStep{Handling: PreviewRuns}
	if len(a.Actions) != 0 {
		step.Summary, step.Targets = a.Actions[0].Summary, a.Actions[0].Targets
	}
	return step
}

func (g Gate) previewConfirmation(call provider.ToolCall, a tools.Assessment) (*tools.Danger, error) {
	if !g.BindConfirmations {
		return nil, nil
	}
	var confirm *tools.Danger
	for _, action := range a.Actions {
		switch {
		case !protectedClass(action.Class):
		case confirm == nil:
			confirm = &tools.Danger{Action: action}
			confirm.Targets = append([]tools.ActionTarget(nil), action.Targets...)
		default:
			confirm.More++
			confirm.Targets = append(confirm.Targets, action.Targets...)
		}
	}
	if g.Ports.Replacement == nil {
		return confirm, nil
	}
	r, err := g.Ports.Replacement(call)
	if err != nil || r == nil || r.Ordinary {
		return confirm, err
	}
	action, _ := r.Confirmation()
	more := 0
	if confirm != nil {
		more = 1 + confirm.More
	}
	return &tools.Danger{Action: action, More: more}, nil
}

func previewRefusal(code string, danger *tools.Danger) PreviewStep {
	step := PreviewStep{Handling: PreviewRefused, Reason: code}
	if danger != nil {
		step.Summary, step.Targets = danger.Summary, danger.Targets
	}
	return step
}

func previewCode(err error) string {
	if errors.Is(err, tools.ErrArguments) || errors.Is(err, registry.ErrArguments) {
		return "invalid_arguments"
	}
	return "not_allowed"
}
