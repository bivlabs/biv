package service

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

type payAccounts struct {
	provider.Backend
	mu      sync.Mutex
	account map[provider.Name]string
	out     map[provider.Name]bool
}

func (a *payAccounts) current(name provider.Name) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.account[name], a.out[name]
}

func (a *payAccounts) set(name provider.Name, account string, out bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.account[name], a.out[name] = account, out
}

func (a *payAccounts) Get(_ context.Context, name provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	account, out := a.current(name)
	if out {
		return provider.Credential{}, provider.ErrCredentials
	}
	return provider.Credential{Mode: mode, AccessToken: "fixture", BindingID: account}, nil
}

func (a *payAccounts) Acquire(_ context.Context, name provider.Name, mode provider.AuthMode, expected string) (access.Snapshot, func(), error) {
	account, out := a.current(name)
	switch {
	case out:
		return access.Snapshot{}, nil, provider.ErrCredentials
	case expected != "" && expected != account:
		return access.Snapshot{}, nil, access.ErrBindingMismatch
	}
	return access.Snapshot{Provider: name, Mode: mode, Configured: true, BindingID: account}, func() {}, nil
}

func (a *payAccounts) Availability(name provider.Name, _ provider.AuthMode) string {
	if _, out := a.current(name); out {
		return "signed_out"
	}
	return ""
}

func (a *payAccounts) Complete(context.Context, provider.Input, func(string) error) (provider.Turn, error) {
	return provider.Turn{Text: "done"}, nil
}

type payFixture struct {
	t        *testing.T
	ctx      context.Context
	s        *Threads
	who      control.Principal
	ws       string
	accounts *payAccounts
	observed time.Time
}

func newPayFixture(t *testing.T) *payFixture {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	a := &payAccounts{account: map[provider.Name]string{provider.OpenAI: "acct-1", provider.Anthropic: "claude-1"}, out: map[provider.Name]bool{}}
	e, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: a,
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: a, provider.Anthropic: a}})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
	s := NewThreads(e, present.English)
	who := offerCaller(t, ctx, s)
	_, err = e.Roster.SetDefault(ctx, nil)
	storagecheck.OK(t, err)
	doc := modelroster.Empty()
	doc.Providers["openai"] = []string{"gpt-fixture", "gpt-other"}
	doc.Providers["anthropic"] = []string{"claude-fixture"}
	_, err = e.Roster.Put(ctx, doc)
	storagecheck.OK(t, err)
	fallback := modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-fixture"}
	_, err = e.Roster.SetSlots(ctx, []modelroster.Slot{{Name: "work", Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-fixture"},
		Fallback: &fallback, SwitchAt: 20, StopAt: 5}})
	storagecheck.OK(t, err)
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	return &payFixture{t: t, ctx: ctx, s: s, who: who, ws: ws, accounts: a, observed: time.Now().UTC().Add(-time.Hour)}
}

func (f *payFixture) plan(openaiUsed, anthropicUsed float64) {
	f.t.Helper()
	for _, r := range []struct {
		name provider.Name
		used float64
	}{{provider.OpenAI, openaiUsed}, {provider.Anthropic, anthropicUsed}} {
		account, _ := f.accounts.current(r.name)
		f.observed = f.observed.Add(time.Second)
		storagecheck.OK(f.t, f.s.Engine.Quota.Record(quota.Status{Provider: string(r.name), Auth: "oauth", BindingID: account, Source: "query",
			ObservedAt: f.observed, Windows: []quota.Window{{Name: "weekly", UsedPercent: r.used}}}))
	}
}

func (f *payFixture) thread(key string) p.ThreadID {
	f.t.Helper()
	th, err := f.s.Start(f.ctx, f.who, p.ThreadStartParams{RequestKey: key, Workspace: f.ws})
	storagecheck.OK(f.t, err)
	return th.Thread.ID
}

func (f *payFixture) start(thread p.ThreadID, key string) error {
	_, err := f.s.StartTurn(f.ctx, f.who, p.TurnStartParams{Thread: thread, RequestKey: key, Text: "inspect"})
	return err
}

func (f *payFixture) turn(thread p.ThreadID, key string) (core.Request, []core.RouteChange, []core.Event) {
	f.t.Helper()
	result, err := f.s.StartTurn(f.ctx, f.who, p.TurnStartParams{Thread: thread, RequestKey: key, Text: "inspect"})
	storagecheck.OK(f.t, err)
	events := packRunEvents(f.t, f.ctx, f.s.Engine, core.RunID(result.Turn.ID))
	var changes []core.RouteChange
	var run *core.Run
	for _, ev := range events {
		if ev.RouteChange != nil {
			changes = append(changes, *ev.RouteChange)
		}
		if ev.Kind == "state" && ev.Run != nil {
			run = ev.Run
		}
	}
	if run == nil || run.State != core.Completed {
		f.t.Fatalf("turn %s did not complete: %+v", key, run)
	}
	return run.Request, changes, events
}

func (f *payFixture) choose(key string, thread p.ThreadID, ask modelroster.Ask, current core.Request) {
	f.t.Helper()
	got, err := f.s.Engine.Roster.Choose(f.ctx, modelroster.ChoiceInput{Ask: ask, Key: key, Thread: string(thread),
		Current: modelroster.Choice{Provider: string(current.Provider), Auth: string(current.Auth), Model: current.Model}})
	if err != nil || got.Result != "changed" {
		f.t.Fatalf("%s: %+v %v", key, got, err)
	}
}

func payNotices(events []core.Event) int {
	turn, _, _ := present.ConvertIn(present.English, events, nil, time.UTC)
	n := 0
	for _, i := range turn.Items {
		if i.Detail != nil && i.Detail.Notice != nil && i.Detail.Notice.Kind == "route_switch" {
			n++
		}
	}
	return n
}

func TestPayAccountStaysWithoutWordsAndOffersTheOtherAtTheStopLine(t *testing.T) {
	f := newPayFixture(t)
	f.plan(90, 10)
	a := f.thread("a")
	first, _, _ := f.turn(a, "a1")
	if first.Provider != provider.OpenAI || !first.PlanSwitchOff || first.ModelChoice == nil || first.ModelChoice.Candidate != "primary" || first.AuthBindingID != "acct-1" {
		t.Fatalf("a new conversation left its primary at the switch line: %+v", first)
	}
	next, changes, events := f.turn(a, "a2")
	if next.Provider != provider.OpenAI || next.AuthBindingID != "acct-1" || next.ModelSlot != "" || next.AllowRouteChange || len(changes) != 0 || payNotices(events) != 0 {
		t.Fatalf("a continuing turn moved without words: %+v %+v", next, changes)
	}
	for _, tc := range []struct {
		name          string
		anthropicUsed float64
		other         bool
	}{{"other has room", 10, true}, {"other low too", 97, false}} {
		f.plan(97, tc.anthropicUsed)
		err := f.start(a, "stop-"+tc.name)
		var stop *core.PlanLimitStopError
		if !errors.As(err, &stop) || stop.Other != tc.other || stop.Routes[0].Provider != "openai" {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var refused *RouteRefused
		if !errors.As(RouteRefusal(err, present.English, time.UTC), &refused) || slices.Contains(refused.Report.Choices, "use_other") != tc.other {
			t.Fatalf("%s: report %+v", tc.name, refused)
		}
	}
}

func TestPayAccountMovesAtThePlanLinesOnlyAfterWordsWithOneNotice(t *testing.T) {
	f := newPayFixture(t)
	f.plan(90, 10)
	b := f.thread("b")
	first, _, _ := f.turn(b, "b1")
	f.choose("allow", b, modelroster.Ask{Switch: modelroster.SwitchAllow, Scope: "conversation"}, first)
	moved, changes, events := f.turn(b, "b2")
	if moved.Provider != provider.Anthropic || moved.ModelChoice == nil || moved.ModelChoice.Reason != "primary_low" ||
		len(changes) != 1 || changes[0].Reason != "limit" || payNotices(events) != 1 {
		t.Fatalf("an allowed plan-line move: %+v %+v", moved, changes)
	}
	stayed, changes, events := f.turn(b, "b3")
	if stayed.Provider != provider.Anthropic || len(changes) != 0 || payNotices(events) != 0 {
		t.Fatalf("the move was announced again: %+v %+v", stayed, changes)
	}
}

func TestPayAccountFollowsTheAttendedPersonsOwnSignIn(t *testing.T) {
	f := newPayFixture(t)
	c := f.thread("c")
	first, _, _ := f.turn(c, "c1")
	f.choose("model", c, modelroster.Ask{Model: "gpt-other", Scope: "conversation"}, first)
	other, _, _ := f.turn(c, "c2")
	if other.Model != "gpt-other" || other.AuthBindingID != "acct-1" || !other.RouteAsked {
		t.Fatalf("a model on the same subscription changed the account: %+v", other)
	}
	f.accounts.set(provider.OpenAI, "acct-2", false)
	replaced, changes, events := f.turn(c, "c3")
	if replaced.AuthBindingID != "acct-2" || replaced.Provider != provider.OpenAI || len(changes) != 1 || !changes[0].AccountChanged || payNotices(events) != 1 {
		t.Fatalf("the new account was not followed once: %+v %+v", replaced, changes)
	}
	again, changes, events := f.turn(c, "c4")
	if again.AuthBindingID != "acct-2" || len(changes) != 0 || payNotices(events) != 0 {
		t.Fatalf("the new account was announced again: %+v %+v", again, changes)
	}
}

func TestPayAccountUnattendedStaysOnItsAccount(t *testing.T) {
	f := newPayFixture(t)
	d := f.thread("d")
	first, _, _ := f.turn(d, "d1")
	f.accounts.set(provider.OpenAI, "acct-2", false)
	runs := []core.Run{{SessionID: core.SessionID(d), Request: first}}
	for _, words := range []bool{false, true} {
		if words {
			f.choose("model", d, modelroster.Ask{Model: "gpt-other", Scope: "conversation"}, first)
		}
		req := core.Request{SessionID: core.SessionID(d), Unattended: true, Loop: core.LoopRequest{Version: 1}}
		storagecheck.OK(t, selectTurnModel(f.ctx, f.s, &req, d, runs, p.LoopRequest{}))
		if req.AuthBindingID != "acct-1" || req.Provider != provider.OpenAI || req.RouteAsked != words {
			t.Fatalf("words=%t: an unattended turn took %q (%+v)", words, req.AuthBindingID, req)
		}
	}
	attended := core.Request{SessionID: core.SessionID(d), Loop: core.LoopRequest{Version: 1}}
	storagecheck.OK(t, selectTurnModel(f.ctx, f.s, &attended, d, runs, p.LoopRequest{}))
	if attended.AuthBindingID != "" || !attended.AllowRouteChange {
		t.Fatalf("an attended turn did not follow the new sign-in: %+v", attended)
	}
}

func TestPayAccountSignedOutPrimaryStartsTheOtherButNeverMovesAConversation(t *testing.T) {
	only := newPayFixture(t)
	only.accounts.set(provider.OpenAI, "acct-1", true)
	fresh, _, _ := only.turn(only.thread("f"), "f1")
	if fresh.Provider != provider.Anthropic || fresh.ModelChoice == nil || fresh.ModelChoice.Reason != "primary_unavailable" {
		t.Fatalf("one signed-in subscription did not run a new conversation: %+v", fresh)
	}
	f := newPayFixture(t)
	e := f.thread("e")
	if first, _, _ := f.turn(e, "e1"); first.Provider != provider.OpenAI {
		t.Fatalf("conversation e started on %s", first.Provider)
	}
	f.accounts.set(provider.OpenAI, "acct-1", true)
	if err := f.start(e, "e2"); err == nil {
		t.Fatal("a conversation moved to the other subscription when its own signed out")
	}
	for _, r := range f.s.Engine.List() {
		if r.SessionID == core.SessionID(e) && r.Request.Provider != provider.OpenAI {
			t.Fatalf("conversation e ran on %s", r.Request.Provider)
		}
	}
}
