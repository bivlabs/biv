package desktoptools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/bivlabs/biv/core/internal/desktop"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

const dragAction desktop.ActionKind = "drag"

type dragKey struct{}

func dragCall(call provider.ToolCall) (d desktop.Drag, isDrag bool, err error) {
	var args struct {
		App    string
		Action desktop.ActionKind
		Ref    string
		Text   *string
		X, Y   *int
		ToX    *int `json:"to_x"`
		ToY    *int `json:"to_y"`
	}
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return d, false, err
	}
	if args.Action != dragAction {
		if args.ToX != nil || args.ToY != nil {
			return d, false, fmt.Errorf("%w: to_x and to_y belong to drag only", tools.ErrArguments)
		}
		return d, false, nil
	}
	if args.Ref != "" || args.Text != nil || args.X == nil || args.Y == nil || args.ToX == nil || args.ToY == nil {
		return d, true, fmt.Errorf("%w: drag takes x, y, to_x and to_y, and no ref or text", tools.ErrArguments)
	}
	if *args.X == *args.ToX && *args.Y == *args.ToY {
		return d, true, fmt.Errorf("%w: drag needs two different points", tools.ErrArguments)
	}
	return desktop.Drag{App: args.App, X: *args.X, Y: *args.Y, ToX: *args.ToX, ToY: *args.ToY}, true, nil
}

func (h *Handlers) assessDrag(ctx context.Context, d desktop.Drag) (context.Context, tools.Assessment, error) {
	client, err := h.authorize(ctx, d.App, true)
	if err != nil {
		return ctx, tools.Assessment{}, err
	}
	target, err := client.ResolveDrag(ctx, d)
	if err != nil {
		return ctx, tools.Assessment{}, err
	}
	if target.From.BundleID != d.App || target.To.BundleID != d.App {
		return ctx, tools.Assessment{}, errors.New("the target app changed; nothing ran")
	}
	return context.WithValue(ctx, dragKey{}, target), dragAssessment(target), nil
}

func (h *Handlers) runDrag(ctx context.Context, call provider.ToolCall) (string, error) {
	approved, ok := ctx.Value(dragKey{}).(desktop.DragTarget)
	if !ok {
		return "", errors.New("computer action has not been assessed")
	}
	d, _, err := dragCall(call)
	if err != nil {
		return "", err
	}
	c, err := h.authorize(ctx, d.App, true)
	if err != nil {
		return "", err
	}
	now, err := c.ResolveDrag(ctx, d)
	if err != nil {
		return "", err
	}
	for _, t := range []desktop.Target{now.From, now.To} {
		if provider.SubscriptionAccountOrigin(t.Origin) && tools.PaymentControl(t.Title+" "+t.Description) {
			return "", tools.ErrSubscriptionPurchase
		}
	}
	if now != approved {
		return "", errors.New("approval_target_changed: the computer target changed; nothing ran")
	}
	if err = h.Turn.CheckAct(); err != nil {
		return "", err
	}
	result, err := c.Drag(ctx, d)
	if err != nil {
		return "", err
	}
	return encode(result)
}

var dropDiscards = regexp.MustCompile(`(?i)\b(trash|bin)\b|휴지통|쓰레기통`)

func dragAssessment(t desktop.DragTarget) tools.Assessment {
	from, to := targetLabel(t.From), targetLabel(t.To)
	risky := assessment(t.From).Danger() != nil || assessment(t.To).Danger() != nil ||
		from == "" || to == "" || dropDiscards.MatchString(to) || t.To.Origin != ""
	if !risky {
		return tools.Assessment{}
	}
	targets := []tools.ActionTarget{{Kind: "app", Value: t.To.BundleID}, {Kind: "label", Value: from}, {Kind: "label", Value: to},
		{Kind: "identifier", Value: t.From.Identifier}, {Kind: "identifier", Value: t.To.Identifier}}
	for _, origin := range []string{t.From.Origin, t.To.Origin} {
		if origin != "" {
			targets = append(targets, tools.ActionTarget{Kind: "url", Value: origin})
		}
	}
	return tools.Assessment{Actions: []tools.Action{{Class: "computer_irreversible", Summary: "Perform a potentially irreversible computer action", Targets: targets}}}
}

func targetLabel(t desktop.Target) string { return strings.TrimSpace(t.Title + " " + t.Description) }
