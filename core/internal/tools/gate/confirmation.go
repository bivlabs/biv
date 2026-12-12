package gate

import (
	"context"
	"errors"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

var ErrTargetChanged = errors.New("approval target changed")

type Confirmation struct {
	Danger      tools.Danger
	State       string
	Check       func(context.Context) error
	apply       func(context.Context) (string, error)
	owned       bool
	replacement *tools.Replacement
	command     tools.CommandPreimages
}

type confirmationKey struct{}

func ReviewableFileEffect(name, class string) bool {
	switch name {
	case "file_batch":
		return class == "protected_file_batch"
	case "read_file", "list_files", "search", "route_map", "write_file", "edit_file", "append_file", "run_command":
		return class == tools.ReplaceFileClass || protectedClass(class) && class != "computer_irreversible" && class != "browser_irreversible"
	}
	return false
}

func (g Gate) ForLoop(enabled bool, workspace string) Gate {
	g.BindConfirmations = enabled
	g.workspace = workspace
	return g
}

func PendingConfirmation(ctx context.Context) *Confirmation {
	c, _ := ctx.Value(confirmationKey{}).(*Confirmation)
	return c
}

func protectedClass(class string) bool {
	switch class {
	case "browser_irreversible", "computer_irreversible", "delete_recursive", "delete_outside", "overwrite_outside",
		"permissions_outside", "shell_startup", "credential_access", "scheduled_job":
		return true
	}
	return false
}

func (g Gate) confirmation(ctx context.Context, call provider.ToolCall, a tools.Assessment) (*Confirmation, error) {
	if !g.BindConfirmations {
		return nil, nil
	}
	if g.prepare != nil && call.Name == "file_batch" {
		return g.prepare(ctx, call)
	}
	c, err := g.classifiedConfirmation(ctx, call, a)
	if err != nil || g.Ports.Replacement == nil {
		return c, err
	}
	r, err := g.Ports.Replacement(call)
	if err != nil || r == nil {
		return c, err
	}
	action, state := r.Confirmation()
	combined := &Confirmation{State: state, Danger: tools.Danger{Action: action}, owned: r.Ordinary, replacement: r}
	if c != nil {
		combined.State += ":" + c.State
		combined.owned = false
		if r.Ordinary {
			combined.Danger = c.Danger
		} else {
			combined.Danger.More += 1 + c.Danger.More
		}
	}
	combined.Check = func(ctx context.Context) error {
		if err := r.Recheck(); err != nil {
			if errors.Is(err, tools.ErrReplacementChanged) {
				return ErrTargetChanged
			}
			return err
		}
		if c != nil {
			return c.Check(ctx)
		}
		return nil
	}
	return combined, nil
}

func (g Gate) classifiedConfirmation(ctx context.Context, call provider.ToolCall, a tools.Assessment) (*Confirmation, error) {
	var actions []tools.Action
	for _, action := range a.Actions {
		if protectedClass(action.Class) {
			actions = append(actions, action)
		}
	}
	if len(actions) == 0 {
		return nil, nil
	}
	d := tools.Danger{Action: actions[0], More: len(actions) - 1}
	d.Targets = append([]tools.ActionTarget(nil), d.Targets...)
	for _, next := range actions[1:] {
		d.Targets = append(d.Targets, next.Targets...)
	}
	fingerprint := func(ctx context.Context, a tools.Assessment) (string, tools.CommandPreimages, error) {
		var page string
		if call.Name == "browser_act" && g.Ports.PageRevision != nil {
			page = g.Ports.PageRevision(ctx)
		}
		return a.ConfirmationSnapshot(g.workspace, page)
	}
	state, images, err := fingerprint(ctx, a)
	if err != nil {
		return nil, err
	}
	if call.Name != "run_command" {
		images = nil
	}
	return &Confirmation{Danger: d, State: state, command: images, Check: func(checkCtx context.Context) error {
		_, now, err := g.assess(checkCtx, call)
		if err != nil {
			return err
		}
		current, _, err := fingerprint(checkCtx, now)
		if err == nil && current != state {
			return ErrTargetChanged
		}
		return err
	}}, nil
}
