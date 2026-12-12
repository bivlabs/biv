package routes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
)

var ErrSlotUnavailable = errors.New("slot unavailable")

const (
	usableSignInFor   = 30 * time.Second
	unusableSignInFor = 5 * time.Second
	SlotSignInWait    = 15 * time.Second
)

type SlotRouteOff struct {
	Role     string `json:"role"`
	Provider string `json:"provider"`
	Auth     string `json:"auth"`
	Model    string `json:"model"`
	Reason   string `json:"reason"`
}

type SlotUnavailable struct {
	Slot      string         `json:"slot"`
	Routes    []SlotRouteOff `json:"routes"`
	CheckedAt time.Time      `json:"checked_at"`
}

type SlotUnavailableError struct {
	SlotUnavailable
}

func (e *SlotUnavailableError) Error() string {
	routes := make([]string, len(e.Routes))
	for i, route := range e.Routes {
		routes[i] = fmt.Sprintf("%s %s/%s %s", route.Role, route.Provider, route.Auth, route.Reason)
	}
	return fmt.Sprintf("%v: model slot %s has no route with a usable sign-in (%s)", ErrSlotUnavailable, e.Slot, strings.Join(routes, "; "))
}

func (e *SlotUnavailableError) Unwrap() error { return ErrSlotUnavailable }

func (e *SlotUnavailableError) Unavailable() *SlotUnavailable {
	wait := e.SlotUnavailable
	wait.Routes = slices.Clone(wait.Routes)
	return &wait
}

func slotUnavailable(slot modelroster.Slot, primary, fallback routeSignIn) error {
	refusal := &SlotUnavailableError{SlotUnavailable{Slot: slot.Name, CheckedAt: primary.checked.UTC(),
		Routes: []SlotRouteOff{routeOff("primary", slot.Primary, primary.reason)}}}
	if slot.Fallback != nil {
		refusal.Routes = append(refusal.Routes, routeOff("fallback", *slot.Fallback, fallback.reason))
		if fallback.checked.After(primary.checked) {
			refusal.CheckedAt = fallback.checked.UTC()
		}
	}
	return refusal
}

func routeOff(role string, route modelroster.Choice, reason string) SlotRouteOff {
	return SlotRouteOff{Role: role, Provider: route.Provider, Auth: route.Auth, Model: route.Model, Reason: reason}
}

type subscriptionRoute struct {
	provider provider.Name
	auth     provider.AuthMode
}

func choiceRoute(choice modelroster.Choice) subscriptionRoute {
	return subscriptionRoute{provider.Name(choice.Provider), provider.AuthMode(choice.Auth)}
}

type routeSignIn struct {
	reason  string
	binding string
	checked time.Time
	stale   bool
}

func (s routeSignIn) keptFor() time.Duration {
	if s.reason == "" {
		return usableSignInFor
	}
	return unusableSignInFor
}

func (r *Owner) CheckSlotSignIns(ctx context.Context, roster modelroster.State, slots ...string) {
	var routes []subscriptionRoute
	for _, name := range slots {
		if name == "" {
			continue
		}
		if slot, found, err := roster.Slot(name); err == nil && found {
			routes = append(routes, choiceRoute(slot.Primary))
			if slot.Fallback != nil {
				routes = append(routes, choiceRoute(*slot.Fallback))
			}
		}
	}
	if len(routes) == 0 {
		return
	}
	r.signInCheck.Lock()
	defer r.signInCheck.Unlock()
	for _, route := range routes {
		now := r.now()
		r.signInMu.Lock()
		known, ok := r.signIns[route]
		generation := r.signInGeneration
		r.signInMu.Unlock()
		if ok && !known.stale && now.Sub(known.checked) < known.keptFor() {
			continue
		}
		reason, binding := r.signInReason(ctx, route)
		if ctx.Err() != nil {
			return
		}
		r.signInMu.Lock()
		if r.signInGeneration == generation {
			r.signIns[route] = routeSignIn{reason: reason, binding: binding, checked: now}
		}
		r.signInMu.Unlock()
	}
}

func (r *Owner) signInReason(ctx context.Context, route subscriptionRoute) (reason, binding string) {
	backend, err := r.Backend(context.Background(), route.provider, route.auth)
	if err != nil {
		return "claude_code_route_off", ""
	}
	if own, ok := backend.(provider.OwnLogin); ok {
		binding, err := own.Login(ctx)
		switch {
		case err == nil:
			return "", binding
		case errors.Is(err, provider.ErrClaudeCodeNotInstalled):
			return "claude_code_not_installed", ""
		default:
			return "claude_code_signed_out", ""
		}
	}
	if r.availability != nil {
		return r.availability(route.provider, route.auth), ""
	}
	return "", ""
}

func (r *Owner) knownSignIn(choice modelroster.Choice) routeSignIn {
	r.signInMu.Lock()
	defer r.signInMu.Unlock()
	return r.signIns[choiceRoute(choice)]
}

func (r *Owner) staleSignIn(route subscriptionRoute) {
	r.signInMu.Lock()
	defer r.signInMu.Unlock()
	if known, ok := r.signIns[route]; ok {
		known.stale = true
		r.signIns[route] = known
	}
	r.signInGeneration++
	close(r.signInChanged)
	r.signInChanged = make(chan struct{})
}

func (r *Owner) SignInSignal() <-chan struct{} {
	r.signInMu.Lock()
	defer r.signInMu.Unlock()
	return r.signInChanged
}

func (r *Owner) slotSignIns(roster modelroster.State, name string) []SlotRouteOff {
	slot, found, err := roster.Slot(name)
	if err != nil || !found {
		return nil
	}
	routes := []SlotRouteOff{routeOff("primary", slot.Primary, r.knownSignIn(slot.Primary).reason)}
	if slot.Fallback != nil {
		routes = append(routes, routeOff("fallback", *slot.Fallback, r.knownSignIn(*slot.Fallback).reason))
	}
	return routes
}

func (r *Owner) WaitForUsableSlot(ctx context.Context, roster modelroster.State, wait *SlotUnavailable, changed <-chan struct{}) {
	for {
		signal := r.SignInSignal()
		r.CheckSlotSignIns(ctx, roster, wait.Slot)
		if !slices.Equal(r.slotSignIns(roster, wait.Slot), wait.Routes) {
			return
		}
		timer := time.NewTimer(SlotSignInWait)
		select {
		case <-timer.C:
		case <-signal:
		case <-changed:
			timer.Stop()
			return
		case <-ctx.Done():
			timer.Stop()
			return
		}
		timer.Stop()
	}
}
