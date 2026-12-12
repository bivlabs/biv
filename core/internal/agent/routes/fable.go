package routes

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

type fableBackend interface {
	provider.Backend
	provider.OwnLogin
	FableSubscription(binding string) (included, overageBlocked bool)
	CompleteFableSubscription(context.Context, provider.Input, func(string) error) (provider.Turn, error)
}

const (
	taskSwitch  = 20
	taskStop    = 3
	FableReason = "task_fable"
)

var (
	fable      = modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-fable-5-2", Effort: "xhigh"}
	taskOpus   = modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-opus-5-5", Effort: "xhigh"}
	taskAstra  = modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.3-astra", Effort: "xhigh"}
	taskMax    = modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.3-astra", Effort: "max"}
	taskSol    = modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.2-sol", Effort: "high"}
	taskSonnet = modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5", Effort: "high"}
)

func starterTask(slot modelroster.Slot, role string) bool {
	if slot.Fallback == nil || slot.SwitchAt != taskSwitch || slot.StopAt != taskStop {
		return false
	}
	pair := func(name string, primary, fallback modelroster.Choice) bool {
		return slot.Name == name && slot.Primary == primary && *slot.Fallback == fallback
	}
	switch role {
	case "complex-requirements":
		return pair("plan", taskOpus, taskAstra)
	case "system-design":
		return pair("engineering", taskAstra, taskOpus)
	case "technical-consult":
		return pair("consult", taskMax, taskOpus)
	case "repeated-failure":
		return pair("repair", taskOpus, taskAstra)
	case "deep-research":
		return pair("research", taskSol, taskSonnet)
	case "critical-review":
		return pair("review", taskOpus, taskAstra)
	}
	return false
}

type FablePin struct {
	fableBackend
	binding  string
	readings quota.Recorder
	now      func() time.Time
}

func (p *FablePin) Binding() string { return p.binding }

func (p *FablePin) Login(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !p.covered() {
		return "", provider.ErrCredentials
	}
	return p.binding, nil
}

func (p *FablePin) Complete(ctx context.Context, in provider.Input, emit func(string) error) (provider.Turn, error) {
	if in.Model != fable.Model || in.Reasoning.Effort != fable.Effort ||
		in.Credential.Mode != provider.OAuth || in.Credential.BindingID != p.binding || !p.covered() {
		return provider.Turn{}, provider.ErrCredentials
	}
	statuses, err := p.readings.Routing()
	if err != nil {
		return provider.Turn{}, err
	}
	now := p.now()
	statuses = p.plans(statuses, now)
	if statuses == nil {
		return provider.Turn{}, provider.ErrCredentials
	}
	if left, _ := PlanLeft(statuses, fable, now); left == nil || *left <= taskStop {
		return provider.Turn{}, ErrPlanLimitStop
	}
	if err := ctx.Err(); err != nil {
		return provider.Turn{}, err
	}
	return p.CompleteFableSubscription(ctx, in, emit)
}

func (p *FablePin) covered() bool {
	included, blocked := p.FableSubscription(p.binding)
	return included && blocked
}

func (p *FablePin) plans(statuses []quota.Status, now time.Time) []quota.Status {
	reports, err := p.readings.List()
	if err != nil {
		return nil
	}
	for _, s := range reports {
		if s.Provider != fable.Provider || s.Auth != fable.Auth || s.BindingID != p.binding {
			continue
		}
		if s.ObservedAt.IsZero() || s.ObservedAt.After(now) || now.Sub(s.ObservedAt) > quota.FreshFor {
			break
		}
		var family, shared bool
		for _, w := range s.Windows {
			if !w.Limits(fable.Model) {
				continue
			}
			if w.ResetAt == nil || !w.ResetAt.After(now) {
				return nil
			}
			switch w.Name {
			case "seven_day_fable", "five_hour_fable":
				family = true
			case "seven_day", "five_hour":
				shared = true
			}
		}
		if !family || !shared {
			break
		}
		filtered := slices.DeleteFunc(slices.Clone(statuses), func(other quota.Status) bool {
			return other.Provider == fable.Provider && other.Auth == fable.Auth && other.BindingID != p.binding
		})
		for _, route := range filtered {
			if route.Provider == fable.Provider && route.Auth == fable.Auth && route.ObservedAt.Equal(s.ObservedAt) {
				return filtered
			}
		}
		break
	}
	return nil
}

func (r *Owner) SelectTask(slot modelroster.Slot, role string, readings quota.Recorder, now time.Time, stay bool) (modelroster.Choice, ModelChoice, *FablePin, error) {
	statuses, err := readings.Routing()
	if err != nil {
		return modelroster.Choice{}, ModelChoice{}, nil, err
	}
	if !stay && starterTask(slot, role) {
		if pin := r.fablePin(readings, now); pin != nil {
			if scoped := pin.plans(statuses, now); scoped != nil {
				chosen, choice, err := r.selectSpecial(slot, scoped, now)
				if chosen == fable {
					choice.Reason = FableReason
					return chosen, choice, pin, err
				}
				return chosen, choice, nil, err
			}
		}
	}
	chosen, choice, err := r.Select(slot, statuses, now, stay)
	return chosen, choice, nil, err
}

func (r *Owner) selectSpecial(slot modelroster.Slot, statuses []quota.Status, now time.Time) (modelroster.Choice, ModelChoice, error) {
	gpt := taskAstra
	if slot.Name == "research" {
		gpt = taskSol
	}
	slot.Primary = fable
	if slot.Name == "consult" {
		slot.Fallback = &taskMax
		return r.Select(slot, statuses, now, false)
	}
	alternatives := slot
	alternatives.Primary, alternatives.Fallback = taskOpus, &gpt
	fallback, _, err := r.Select(alternatives, statuses, now, false)
	slot.Fallback = nil
	if err == nil {
		slot.Fallback = &fallback
	}
	chosen, choice, result := r.Select(slot, statuses, now, false)
	var primary, other *PlanLimitStopError
	if errors.As(result, &primary) && errors.As(err, &other) {
		primary.Until = earliest(primary.Until, other.Until)
		primary.Routes = append(primary.Routes, other.Routes...)
	}
	return chosen, choice, result
}

func (r *Owner) fablePin(readings quota.Recorder, now time.Time) *FablePin {
	switched := r.SignInSignal()
	backend, err := r.Backend(context.Background(), provider.Anthropic, provider.OAuth)
	b, ok := backend.(fableBackend)
	if err != nil || !ok {
		return nil
	}
	in := r.knownSignIn(fable)
	if in.reason != "" || in.stale || in.binding == "" || now.Before(in.checked) || now.Sub(in.checked) >= usableSignInFor {
		return nil
	}
	p := &FablePin{b, in.binding, readings, r.now}
	if !p.covered() || switched != r.SignInSignal() {
		return nil
	}
	return p
}
