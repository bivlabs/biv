package routes

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/quota"
)

var ErrPlanLimitStop = errors.New("plan limit stop")

type ModelChoice struct {
	Slot         string   `json:"slot"`
	Candidate    string   `json:"candidate"`
	Reason       string   `json:"reason"`
	PrimaryLeft  *float64 `json:"primary_left_percent,omitempty"`
	FallbackLeft *float64 `json:"fallback_left_percent,omitempty"`
}

func (r *Owner) Select(slot modelroster.Slot, statuses []quota.Status, now time.Time, stay bool) (modelroster.Choice, ModelChoice, error) {
	primaryIn, fallbackIn := r.knownSignIn(slot.Primary), routeSignIn{}
	if slot.Fallback != nil {
		fallbackIn = r.knownSignIn(*slot.Fallback)
	}
	var other *modelroster.Choice
	switch {
	case primaryIn.reason != "" && (slot.Fallback == nil || fallbackIn.reason != ""):
		return modelroster.Choice{}, ModelChoice{}, slotUnavailable(slot, primaryIn, fallbackIn)
	case primaryIn.reason != "":
		primaryLeft, _ := PlanLeft(statuses, slot.Primary, now)
		left, reset := PlanLeft(statuses, *slot.Fallback, now)
		if left != nil && *left <= float64(slot.StopAt) {
			return modelroster.Choice{}, ModelChoice{}, planStop(slot, reset, routeLeft("fallback", *slot.Fallback, left, reset))
		}
		return *slot.Fallback, ModelChoice{Slot: slot.Name, Candidate: "fallback",
			Reason: "primary_unavailable", PrimaryLeft: primaryLeft, FallbackLeft: left}, nil
	case fallbackIn.reason != "":
		slot.Fallback = nil
	case stay:
		other, slot.Fallback = slot.Fallback, nil
	}
	choice := ModelChoice{Slot: slot.Name, Candidate: "primary", Reason: "primary"}
	chosen := slot.Primary
	primaryLeft, primaryReset := PlanLeft(statuses, slot.Primary, now)
	choice.PrimaryLeft = primaryLeft
	primaryStopped := primaryLeft != nil && *primaryLeft <= float64(slot.StopAt)
	primary := routeLeft("primary", slot.Primary, primaryLeft, primaryReset)
	if slot.Fallback != nil && primaryLeft != nil {
		fallbackLeft, fallbackReset := PlanLeft(statuses, *slot.Fallback, now)
		choice.FallbackLeft = fallbackLeft
		switch {
		case primaryStopped && (fallbackLeft == nil || *fallbackLeft > float64(slot.StopAt)):
			chosen, choice.Candidate, choice.Reason = *slot.Fallback, "fallback", "primary_stopped"
		case primaryStopped:
			return modelroster.Choice{}, ModelChoice{}, planStop(slot, earliest(primaryReset, fallbackReset), primary,
				routeLeft("fallback", *slot.Fallback, fallbackLeft, fallbackReset))
		case *primaryLeft <= float64(slot.SwitchAt) && fallbackLeft != nil && *fallbackLeft > *primaryLeft:
			chosen, choice.Candidate, choice.Reason = *slot.Fallback, "fallback", "primary_low"
		}
	} else if primaryStopped {
		stop := planStop(slot, primaryReset, primary)
		stop.Other = other != nil && r.Open(*other, statuses, now, slot.StopAt)
		return modelroster.Choice{}, ModelChoice{}, stop
	}
	return chosen, choice, nil
}

func (r *Owner) Open(route modelroster.Choice, statuses []quota.Status, now time.Time, stopAt int) bool {
	left, _ := PlanLeft(statuses, route, now)
	return r.knownSignIn(route).reason == "" && left != nil && *left > float64(stopAt)
}

func PlanLeft(statuses []quota.Status, route modelroster.Choice, now time.Time) (*float64, *time.Time) {
	var latest *quota.Status
	for i := range statuses {
		status := &statuses[i]
		if status.Provider == route.Provider && status.Auth == route.Auth &&
			(latest == nil || status.ObservedAt.After(latest.ObservedAt)) {
			latest = status
		}
	}
	if latest == nil || len(latest.Windows) == 0 {
		return nil, nil
	}
	used := 0.0
	var reset *time.Time
	for _, window := range latest.Windows {
		if window.ResetAt != nil && !window.ResetAt.After(now) || !window.Limits(route.Model) {
			continue
		}
		if window.UsedPercent >= used {
			used, reset = window.UsedPercent, window.ResetAt
		}
	}
	left := 100 - used
	return &left, reset
}

func earliest(a, b *time.Time) *time.Time {
	if a == nil || b != nil && b.Before(*a) {
		return b
	}
	return a
}

type PlanRouteLeft struct {
	Role        string     `json:"role"`
	Provider    string     `json:"provider"`
	Auth        string     `json:"auth"`
	Model       string     `json:"model"`
	LeftPercent *float64   `json:"left_percent,omitempty"`
	ResetAt     *time.Time `json:"reset_at,omitempty"`
}

type PlanLimitWait struct {
	Slot    string          `json:"slot"`
	StopAt  int             `json:"stop_at_percent"`
	ResetAt *time.Time      `json:"reset_at,omitempty"`
	Routes  []PlanRouteLeft `json:"routes"`
}

type PlanLimitStopError struct {
	Slot   string
	StopAt int
	Until  *time.Time
	Routes []PlanRouteLeft
	Other  bool
}

func (e *PlanLimitStopError) Error() string {
	until := "an unreported time"
	if e.Until != nil {
		until = e.Until.UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf("%v: model slot %s has no route above its %d%% stop line until %s", ErrPlanLimitStop, e.Slot, e.StopAt, until)
}

func (e *PlanLimitStopError) Unwrap() error { return ErrPlanLimitStop }

func (e *PlanLimitStopError) Wait() *PlanLimitWait {
	return &PlanLimitWait{Slot: e.Slot, StopAt: e.StopAt, ResetAt: e.Until, Routes: slices.Clone(e.Routes)}
}

func planStop(slot modelroster.Slot, reset *time.Time, routes ...PlanRouteLeft) *PlanLimitStopError {
	return &PlanLimitStopError{Slot: slot.Name, StopAt: slot.StopAt, Until: reset, Routes: routes}
}

func routeLeft(role string, route modelroster.Choice, left *float64, reset *time.Time) PlanRouteLeft {
	return PlanRouteLeft{Role: role, Provider: route.Provider, Auth: route.Auth, Model: route.Model, LeftPercent: left, ResetAt: reset}
}
