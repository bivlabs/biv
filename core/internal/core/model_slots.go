package core

import (
	"context"
	"fmt"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/routes"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

var (
	ErrPlanLimitStop   = routes.ErrPlanLimitStop
	ErrSlotUnavailable = routes.ErrSlotUnavailable
)

type ModelChoice = routes.ModelChoice
type PlanRouteLeft = routes.PlanRouteLeft
type PlanLimitWait = routes.PlanLimitWait
type PlanLimitStopError = routes.PlanLimitStopError
type SlotRouteOff = routes.SlotRouteOff
type SlotUnavailable = routes.SlotUnavailable
type SlotUnavailableError = routes.SlotUnavailableError

func (e *Engine) resolveModelSlot(request Request, now time.Time) (Request, error) {
	resolved, _, err := resolveSlot(e, request, "", now)
	return resolved, err
}

func resolveSlot(e *Engine, request Request, role string, now time.Time) (Request, *routes.FablePin, error) {
	slot, found, err := e.Roster.Slot(request.ModelSlot)
	if err != nil {
		return Request{}, nil, err
	}
	if !found {
		return Request{}, nil, fmt.Errorf("%w: model slot %q is not set", ErrInvalid, request.ModelSlot)
	}
	chosen, choice, pin, err := e.routes.SelectTask(slot, role, e.Quota, now, request.PlanSwitchOff)
	if err != nil {
		return Request{}, nil, err
	}
	resolved, err := slotRoute(request, chosen, choice)
	return resolved, pin, err
}

func readyTaskRoute(e *Engine, parentID RunID, task *TaskRequest, prior Request) (Request, *routes.FablePin, error) {
	parent := e.runs[parentID]
	var role string
	var lead Request
	if task != nil && task.Role != "" && task.ModelSlot == prior.ModelSlot && task.ContinueRunID == "" &&
		!prior.PlanSwitchOff && prior.EffortIntent == "" && !prior.RouteAsked && parent != nil && !pinnedTree(parent) {
		run, _ := parent.journal.state()
		lead = run.Request
		if lead.Auth == provider.OAuth {
			role = task.Role
		}
	}
	resolved, pin, err := resolveSlot(e, prior, role, e.now())
	if err != nil || pin == nil {
		return resolved, nil, err
	}
	for _, previous := range []Request{lead, prior} {
		if previous.Provider == provider.Anthropic && previous.AuthBindingID != "" && previous.AuthBindingID != pin.Binding() {
			return Request{}, nil, fmt.Errorf("%w: subscription account changed", ErrConflict)
		}
	}
	resolved.AuthBindingID = pin.Binding()
	return resolved, pin, nil
}

func turnEffort(e *Engine, request Request) string {
	if request.EffortIntent == "" {
		return request.Reasoning.Effort
	}
	offered, known := e.windows.efforts(ModelQuery{request.Provider, request.Auth, request.Model})
	return modelroster.ResolveEffort(request.EffortIntent, request.Reasoning.Effort, offered, known)
}

func HoldSubscription(ctx context.Context, e *Engine, slotName string, request Request) error {
	slot, found, err := e.Roster.Slot(slotName)
	if err != nil || !found {
		return err
	}
	statuses, err := e.Quota.Routing()
	if err != nil {
		return err
	}
	now := e.now()
	stop := slotStop(statuses, now, slot.Name, slot.StopAt, request)
	if stop == nil {
		return nil
	}
	other := slot.Fallback
	if other != nil && other.Provider == string(request.Provider) {
		other = &slot.Primary
	}
	if other != nil && other.Provider != string(request.Provider) {
		e.routes.CheckSlotSignIns(ctx, e.Roster, slot.Name)
		stop.Other = e.routes.Open(*other, statuses, now, slot.StopAt)
	}
	return stop
}

func slotStop(statuses []quota.Status, now time.Time, slot string, stopAt int, request Request) *PlanLimitStopError {
	window := quota.LimitingWindow(statuses, string(request.Provider), string(request.Auth), request.AuthBindingID, request.Model, now)
	if window == nil {
		return nil
	}
	left := 100 - window.UsedPercent
	if left > float64(stopAt) {
		return nil
	}
	route := PlanRouteLeft{Role: "primary", Provider: string(request.Provider), Auth: string(request.Auth), Model: request.Model, LeftPercent: &left, ResetAt: window.ResetAt}
	return &PlanLimitStopError{Slot: slot, StopAt: stopAt, Until: window.ResetAt, Routes: []PlanRouteLeft{route}}
}

func SignedInAccount(ctx context.Context, e *Engine, name provider.Name, auth provider.AuthMode) string {
	own, delegated, err := e.routes.OwnLogin(ctx, name, auth)
	if err != nil {
		return ""
	}
	if delegated {
		binding, err := own.Login(ctx)
		if err != nil {
			return ""
		}
		return binding
	}
	bindings, binds := e.config.Credentials.(credentialBindings)
	if !binds {
		return ""
	}
	snapshot, release, err := bindings.Acquire(ctx, name, auth, "")
	if err != nil {
		return ""
	}
	if release != nil {
		release()
	}
	return snapshot.BindingID
}

func slotRoute(request Request, chosen modelroster.Choice, choice ModelChoice) (Request, error) {
	request.Provider, request.Auth, request.Model = provider.Name(chosen.Provider), provider.AuthMode(chosen.Auth), chosen.Model
	request.Reasoning = provider.Reasoning{Effort: chosen.Effort}
	request.AllowRouteChange = true
	request.AuthBindingID = ""
	request.ModelChoice = &choice
	return ParseRequest(request)
}
