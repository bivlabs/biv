package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/slotsfixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

type threadRouteSignedOut struct{ turnFixture }

func (threadRouteSignedOut) Login(context.Context) (string, error) {
	return "", provider.ErrCredentials
}
func (threadRouteSignedOut) SignInCommand() string { return "sign-in" }

type threadRouteFix struct {
	ctx      context.Context
	s        *service.Threads
	engine   *core.Engine
	store    *control.Store
	operator control.Principal
	who      control.Principal
	ws       string
}

func threadRouteSetup(t *testing.T, claude provider.Backend) threadRouteFix {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	store, operator := legacyPrincipal(t)
	if claude == nil {
		claude = turnFixture{}
	}
	engine, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: turnFixture{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: turnFixture{}, provider.Anthropic: claude}})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, engine.Close()) })
	var slots []modelroster.Slot
	storagecheck.OK(t, json.Unmarshal([]byte(slotsfixture.Recommended), &slots))
	_, err = engine.Roster.SetSlots(ctx, slots)
	storagecheck.OK(t, err)
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	f := threadRouteFix{ctx: ctx, s: service.NewThreads(engine, present.English), engine: engine, store: store, operator: operator, ws: ws}
	f.who = f.principal(t, "screen", []string{"/"}, "submit", "read", "control")
	return f
}

func (f threadRouteFix) principal(t *testing.T, name string, workspaces []string, grants ...string) control.Principal {
	t.Helper()
	issued, err := f.store.Register(f.operator, control.Registration{RequestID: name, ClientName: name,
		Workspaces: workspaces, Grants: grants, ExpiresAt: time.Now().Add(time.Hour)})
	storagecheck.OK(t, err)
	who, err := f.store.Authenticate(issued.Token)
	storagecheck.OK(t, err)
	return who
}

func (f threadRouteFix) start(t *testing.T, key string) p.ThreadID {
	t.Helper()
	thread, err := f.s.Start(f.ctx, f.who, p.ThreadStartParams{Workspace: f.ws, RequestKey: key})
	storagecheck.OK(t, err)
	return thread.Thread.ID
}

func (f threadRouteFix) route(thread p.ThreadID, key, plan string) (p.ThreadRouteResult, error) {
	return service.ThreadRoute{Threads: f.s}.Choose(f.ctx, f.who, p.ThreadRouteParams{Thread: thread, RequestKey: key, Plan: plan})
}

func (f threadRouteFix) turn(t *testing.T, thread p.ThreadID, key string) core.Request {
	t.Helper()
	result, err := f.s.StartTurn(f.ctx, f.who, p.TurnStartParams{RequestKey: key, Thread: thread, Text: "Continue."})
	storagecheck.OK(t, err)
	id := core.RunID(result.Turn.ID)
	for {
		run, _, changed, err := f.engine.Snapshot(id, 0)
		storagecheck.OK(t, err)
		if run.State != core.Running {
			if run.State != core.Completed {
				t.Fatalf("turn %s: %s: %s", key, run.State, run.Error)
			}
			return run.Request
		}
		select {
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		case <-changed:
		}
	}
}

func threadRouteWant(t *testing.T, step string, got p.ThreadRouteResult, err error, want p.ThreadRouteResult) {
	t.Helper()
	if err != nil || got != want {
		t.Fatalf("%s: %+v %v, want %+v", step, got, err, want)
	}
}

func TestThreadRouteBeforeTheFirstTurn(t *testing.T) {
	f := threadRouteSetup(t, nil)
	a := f.start(t, "a")
	got, err := f.route(a, "", "")
	threadRouteWant(t, "read", got, err, p.ThreadRouteResult{Plan: p.RoutePlanAuto})
	got, err = f.route(a, "k1", p.RoutePlanClaude)
	threadRouteWant(t, "claude", got, err, p.ThreadRouteResult{Plan: p.RoutePlanClaude, Result: p.RouteChanged})
	if a1 := f.turn(t, a, "a1"); a1.Provider != provider.Anthropic || a1.Model != "claude-sonnet-5-5" || !a1.RouteAsked {
		t.Fatalf("the first turn did not take the plan chosen before it: %s/%s asked=%t", a1.Provider, a1.Model, a1.RouteAsked)
	}
	if b1 := f.turn(t, f.start(t, "b"), "b1"); b1.Provider != provider.OpenAI || b1.ModelSlot != "work" {
		t.Fatalf("another conversation moved: %s slot=%q", b1.Provider, b1.ModelSlot)
	}
}

func TestThreadRouteLetBivChooseReturnsToTheSlot(t *testing.T) {
	f := threadRouteSetup(t, nil)
	a := f.start(t, "a")
	if a1 := f.turn(t, a, "a1"); a1.Provider != provider.OpenAI || a1.ModelSlot != "work" {
		t.Fatalf("a1: %s slot=%q", a1.Provider, a1.ModelSlot)
	}
	got, err := f.route(a, "k1", p.RoutePlanClaude)
	threadRouteWant(t, "claude", got, err, p.ThreadRouteResult{Plan: p.RoutePlanClaude, Result: p.RouteChanged})
	if a2 := f.turn(t, a, "a2"); a2.Provider != provider.Anthropic || !a2.RouteAsked {
		t.Fatalf("a2: %s asked=%t", a2.Provider, a2.RouteAsked)
	}
	got, err = f.route(a, "k2", p.RoutePlanAuto)
	threadRouteWant(t, "auto", got, err, p.ThreadRouteResult{Plan: p.RoutePlanAuto, Result: p.RouteChanged})
	a3 := f.turn(t, a, "a3")
	if a3.Provider != provider.OpenAI || a3.Model != "gpt-6.2-sol" || a3.ModelSlot != "work" || a3.RouteAsked {
		t.Fatalf("a3 did not return to the work slot: %s/%s slot=%q asked=%t", a3.Provider, a3.Model, a3.ModelSlot, a3.RouteAsked)
	}
	if a4 := f.turn(t, a, "a4"); a4.Provider != provider.OpenAI || a4.RouteAsked {
		t.Fatalf("a4: %s asked=%t", a4.Provider, a4.RouteAsked)
	}
	got, err = f.route(a, "k3", p.RoutePlanAuto)
	threadRouteWant(t, "auto again", got, err, p.ThreadRouteResult{Plan: p.RoutePlanAuto, Result: p.RouteUnchanged})
}

func TestThreadRouteRepeatsAndConflicts(t *testing.T) {
	f := threadRouteSetup(t, nil)
	a := f.start(t, "a")
	want := p.ThreadRouteResult{Plan: p.RoutePlanClaude, Result: p.RouteChanged}
	for range 2 {
		got, err := f.route(a, "k", p.RoutePlanClaude)
		threadRouteWant(t, "claude", got, err, want)
	}
	if _, err := f.route(a, "k", p.RoutePlanChatGPT); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("the same key for another plan = %v", err)
	}
	got, err := f.route(a, "k2", p.RoutePlanClaude)
	threadRouteWant(t, "claude again", got, err, p.ThreadRouteResult{Plan: p.RoutePlanClaude, Result: p.RouteUnchanged})
	for _, q := range []struct{ key, plan string }{{"", p.RoutePlanClaude}, {"k3", "other"}} {
		if _, err := f.route(a, q.key, q.plan); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%+v = %v", q, err)
		}
	}
}

func TestThreadRouteAccess(t *testing.T) {
	f := threadRouteSetup(t, nil)
	a := f.start(t, "a")
	elsewhere, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	reader := f.principal(t, "reader", []string{"/"}, "submit", "read")
	writer := f.principal(t, "writer", []string{"/"}, "submit", "control")
	stranger := f.principal(t, "stranger", []string{elsewhere}, "submit", "read", "control")
	choose := func(who control.Principal, thread p.ThreadID, key, plan string) (p.ThreadRouteResult, error) {
		return service.ThreadRoute{Threads: f.s}.Choose(f.ctx, who, p.ThreadRouteParams{Thread: thread, RequestKey: key, Plan: plan})
	}
	if _, err := choose(reader, a, "k", p.RoutePlanClaude); !errors.Is(err, control.ErrForbidden) {
		t.Fatalf("a reader chose: %v", err)
	}
	got, err := choose(reader, a, "", "")
	threadRouteWant(t, "reader reads", got, err, p.ThreadRouteResult{Plan: p.RoutePlanAuto})
	if _, err := choose(writer, a, "", ""); !errors.Is(err, control.ErrForbidden) {
		t.Fatalf("a caller without read read: %v", err)
	}
	if _, err := choose(stranger, a, "k", p.RoutePlanClaude); !errors.Is(err, control.ErrForbidden) {
		t.Fatalf("a caller of another folder chose: %v", err)
	}
	if _, err := choose(f.who, "nothing", "", ""); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("an unknown conversation = %v", err)
	}
}

func TestThreadRouteRefusalsWriteNothing(t *testing.T) {
	refused := func(reason string) p.ThreadRouteResult {
		return p.ThreadRouteResult{Plan: p.RoutePlanAuto, Result: p.RouteRefused, Reason: reason}
	}
	t.Run("signed out", func(t *testing.T) {
		f := threadRouteSetup(t, threadRouteSignedOut{})
		got, err := f.route(f.start(t, "a"), "k", p.RoutePlanClaude)
		threadRouteWant(t, "claude", got, err, refused(p.RouteSignInNeeded))
	})
	t.Run("plan stopped", func(t *testing.T) {
		f := threadRouteSetup(t, nil)
		storagecheck.OK(t, f.engine.Quota.Record(quota.Status{Provider: "anthropic", Auth: "oauth", Source: "query", ObservedAt: time.Now().UTC(),
			Windows: []quota.Window{{Name: "weekly", UsedPercent: 98}}}))
		got, err := f.route(f.start(t, "a"), "k", p.RoutePlanClaude)
		threadRouteWant(t, "claude", got, err, refused(p.RoutePlanStopped))
	})
	t.Run("work nobody attends", func(t *testing.T) {
		f := threadRouteSetup(t, nil)
		f.ctx = service.WithAttendanceConnection(f.ctx, f.who)
		thread, err := f.s.Start(f.ctx, f.who, p.ThreadStartParams{Workspace: f.ws, RequestKey: "a", Attendance: p.Unattended})
		storagecheck.OK(t, err)
		got, err := f.route(thread.Thread.ID, "k", p.RoutePlanClaude)
		threadRouteWant(t, "claude", got, err, refused(p.RouteUnavailableHere))
	})
}
