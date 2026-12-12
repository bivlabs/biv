package tools

import "context"

type commandPreimage struct{ path, image string }

type CommandPreimages map[ActionTarget]commandPreimage

type commandObservation struct {
	images  CommandPreimages
	targets []ActionTarget
}

type commandTargetsKey struct{}

func (p CommandPreimages) Bind(ctx context.Context, targets []ActionTarget) context.Context {
	return context.WithValue(ctx, commandTargetsKey{}, commandObservation{p, targets})
}

type TargetEndState struct {
	ActionTarget
	State string `json:"state"`
}

type CommandTargetReceipt struct {
	Itemized bool             `json:"itemized"`
	Targets  []TargetEndState `json:"targets"`
}

func observedCommandTargets(ctx context.Context) *CommandTargetReceipt {
	c, ok := ctx.Value(commandTargetsKey{}).(commandObservation)
	if !ok {
		return nil
	}
	out := &CommandTargetReceipt{Targets: make([]TargetEndState, 0, len(c.targets))}
	seen := make(map[ActionTarget]bool)
	for _, target := range c.targets {
		if seen[target] {
			continue
		}
		seen[target] = true
		state := "unknown"
		if before, ok := c.images[target]; ok {
			if now, err := confirmationPreimage(before.path); err == nil {
				state = "unchanged"
				if now != before.image {
					state = "changed"
				}
			}
		}
		out.Targets = append(out.Targets, TargetEndState{target, state})
	}
	return out
}
