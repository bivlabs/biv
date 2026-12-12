package service_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	"github.com/bivlabs/biv/core/internal/vcs"
	p "github.com/bivlabs/biv/core/protocol"
)

type subscriptionVault struct {
	access.Vault
	result                      credentials.ProbeResult
	second                      credentials.ProbeState
	afterProbe                  func()
	probes, loads, other, saves atomic.Int32
}

func (v *subscriptionVault) Configured(n provider.Name, m provider.AuthMode) (bool, error) {
	if n != provider.OpenAI || m != provider.OAuth {
		v.other.Add(1)
	}
	return true, nil
}
func (v *subscriptionVault) Probe(_ context.Context, n provider.Name, m provider.AuthMode) credentials.ProbeResult {
	if v.afterProbe != nil {
		v.afterProbe()
	}
	if n != provider.OpenAI || m != provider.OAuth {
		v.other.Add(1)
	}
	if v.probes.Add(1) == 2 && v.second != "" {
		return credentials.ProbeResult{State: v.second}
	}
	return v.result
}
func (v *subscriptionVault) Load(_ context.Context, n provider.Name, m provider.AuthMode) (provider.Credential, error) {
	v.loads.Add(1)
	if n != provider.OpenAI || m != provider.OAuth {
		v.other.Add(1)
	}
	return provider.Credential{Mode: m, AccessToken: "fixture"}, nil
}
func (v *subscriptionVault) Save(context.Context, provider.Name, provider.Credential) error {
	v.saves.Add(1)
	return provider.ErrInvalidInput
}

type subscriptionBackend struct {
	provider.Backend
	generations, opens, refreshes atomic.Int32
}

func (b *subscriptionBackend) Complete(context.Context, provider.Input, func(string) error) (provider.Turn, error) {
	b.generations.Add(1)
	return provider.Turn{Text: "ok"}, nil
}
func (b *subscriptionBackend) BeginOAuth(string) (provider.Login, error) {
	b.opens.Add(1)
	return provider.Login{}, provider.ErrInvalidInput
}
func (b *subscriptionBackend) RefreshOAuth(context.Context, provider.Credential) (provider.Credential, error) {
	b.refreshes.Add(1)
	return provider.Credential{}, provider.ErrInvalidInput
}

type externalSubscription struct {
	subscriptionBackend
	logins, statuses atomic.Int32
	executable       string
}

func (b *externalSubscription) Login(ctx context.Context) (string, error) {
	b.logins.Add(1)
	return "external-binding", exec.CommandContext(ctx, b.executable, "auth", "status").Run()
}
func (b *externalSubscription) SignInCommand() string { panic("unexpected login command") }
func (b *externalSubscription) SubscriptionStatus(context.Context, string, claudecode.StatusRunner) access.SignInState {
	b.statuses.Add(1)
	return access.SignInUsable
}

type signInFixture struct {
	s                       *service.Threads
	ctx                     context.Context
	who                     control.Principal
	q                       p.TurnStartParams
	dir, workspace, binding string
	v                       *subscriptionVault
	b                       *subscriptionBackend
	external                *externalSubscription
	turnSaves               *atomic.Int32
}

func newSignInFixture(t *testing.T, primary provider.Name, attendance p.Attendance, slot bool, extraGrants ...string) signInFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	store, op := legacyPrincipal(t)
	client, err := store.Register(op, control.Registration{RequestID: "caller", ClientName: "caller",
		Workspaces: []string{"/"}, Grants: append([]string{"submit", "read"}, extraGrants...), ExpiresAt: time.Now().Add(time.Hour)})
	storagecheck.OK(t, err)
	who, err := store.Authenticate(client.Token)
	storagecheck.OK(t, err)
	ctx = service.WithAttendanceConnection(ctx, who)
	dir := t.TempDir()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	v := &subscriptionVault{result: credentials.ProbeResult{State: credentials.ProbeUsable}}
	b, external := new(subscriptionBackend), new(externalSubscription)
	external.executable = filepath.Join(t.TempDir(), "fixture")
	storagecheck.OK(t, os.WriteFile(external.executable, []byte("#!/bin/sh\nprintf x >> \"$0.launched\"\n"), 0700))
	backends := map[provider.Name]provider.Backend{provider.OpenAI: b, provider.Anthropic: external}
	m := access.New(v, backends)
	t.Cleanup(func() { storagecheck.OK(t, m.Close()) })
	pin, err := m.Status(ctx, provider.OpenAI, provider.OAuth)
	storagecheck.OK(t, err)
	turnSaves := new(atomic.Int32)
	e, err := activefixture.New(t, ctx, core.Config{Directory: dir, Credentials: m, Backends: backends,
		TurnStart: func(context.Context, core.Run) (core.SavePoint, error) {
			turnSaves.Add(1)
			return core.SavePoint{}, nil
		},
		TurnEnd: func(context.Context, core.Run, core.SavePoint, string, vcs.Writes) (core.TurnRange, error) {
			return core.TurnRange{}, nil
		},
	})
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, e.Close()) })
	choice := modelroster.Choice{Provider: string(primary), Auth: "oauth", Model: "fixture"}
	if slot {
		fallback := modelroster.Choice{Provider: string(provider.Anthropic), Auth: "oauth", Model: "other"}
		_, err = e.Roster.SetSlots(ctx, []modelroster.Slot{{Name: "work", Primary: choice, Fallback: &fallback, SwitchAt: 20, StopAt: 5}})
	} else {
		value := modelroster.Default(choice)
		_, err = e.Roster.SetDefault(ctx, &value)
	}
	storagecheck.OK(t, err)
	s := service.NewThreads(e, present.English)
	th, err := s.Start(ctx, who, p.ThreadStartParams{Workspace: ws, RequestKey: "reserve", Attendance: attendance})
	storagecheck.OK(t, err)
	return signInFixture{s, ctx, who, p.TurnStartParams{Thread: th.Thread.ID, RequestKey: "turn", Text: "inspect"}, dir, ws, pin.BindingID, v, b, external, turnSaves}
}

func (f signInFixture) refused(t *testing.T, reason access.SignInState) {
	t.Helper()
	_, err := f.s.StartTurn(f.ctx, f.who, f.q)
	var result *core.SignInRequiredError
	if !errors.Is(err, provider.ErrCredentials) || !errors.As(err, &result) || result.Outcome() != p.RunSignInRequired || result.Reason != reason {
		t.Fatalf("start error=%v, want sign_in_required/%s", err, reason)
	}
	journals, err := filepath.Glob(filepath.Join(f.dir, "runs", "*.jsonl"))
	storagecheck.OK(t, err)
	files, err := os.ReadDir(f.workspace)
	storagecheck.OK(t, err)
	if _, err := os.Stat(f.external.executable + ".launched"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected executable launch: %v", err)
	}
	if len(f.s.Engine.List()) != 0 || len(journals) != 0 || len(files) != 0 || len(f.s.ReservedThreads()) != 1 || f.turnSaves.Load() != 0 ||
		f.v.loads.Load() != 0 || f.v.saves.Load() != 0 || f.v.other.Load() != 0 || f.b.generations.Load() != 0 ||
		f.b.opens.Load() != 0 || f.b.refreshes.Load() != 0 || f.external.logins.Load() != 0 || f.external.statuses.Load() != 0 || f.external.generations.Load() != 0 {
		t.Fatal("refused start had an observable side effect")
	}
}

func (f signInFixture) admitted(t *testing.T) core.Run {
	t.Helper()
	turn, err := f.s.StartTurn(f.ctx, f.who, f.q)
	storagecheck.OK(t, err)
	for {
		run, _, changed, err := f.s.Engine.Snapshot(core.RunID(turn.Turn.ID), 0)
		storagecheck.OK(t, err)
		if run.State == core.Completed {
			return run
		}
		if run.State != core.Running {
			t.Fatalf("terminal state %s: %s", run.State, run.Error)
		}
		select {
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		case <-changed:
		}
	}
}

func TestUnattendedSignInReasonBeforeAdmission(t *testing.T) {
	for _, tc := range []struct {
		state credentials.ProbeState
		want  access.SignInState
	}{
		{credentials.ProbeAbsent, access.SignInAbsent}, {credentials.ProbeLocked, access.SignInLocked}, {credentials.ProbeUnavailable, access.SignInTransient},
	} {
		t.Run(string(tc.state), func(t *testing.T) {
			f := newSignInFixture(t, provider.OpenAI, p.Unattended, false)
			f.v.result.State = tc.state
			f.q.Attachments = []p.BlobRef{"invalid"}
			f.refused(t, tc.want)
		})
	}
	t.Run("usable", func(t *testing.T) {
		f := newSignInFixture(t, provider.OpenAI, p.Unattended, false)
		r := f.admitted(t)
		if f.admitted(t).ID != r.ID || len(f.s.Engine.List()) != 1 || f.v.probes.Load() != 2 || r.Request.AuthBindingID != f.binding || f.b.generations.Load() != 1 {
			t.Fatal("pin, recheck, or replay differed")
		}
	})
}

func TestNoUnattendedLoginPromptOrFallback(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result credentials.ProbeResult
		want   access.SignInState
	}{
		{"expired", credentials.ProbeResult{State: credentials.ProbeUsable, ExpiresAt: time.Unix(1, 0)}, access.SignInTransient},
		{"locked", credentials.ProbeResult{State: credentials.ProbeLocked}, access.SignInLocked},
		{"retry", credentials.ProbeResult{State: credentials.ProbeUnreadable}, access.SignInTransient},
		{"absent", credentials.ProbeResult{State: credentials.ProbeAbsent}, access.SignInAbsent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSignInFixture(t, provider.OpenAI, p.Attended, true)
			f.v.result = tc.result
			f.refused(t, tc.want)
		})
	}
	t.Run("locked-at-admission", func(t *testing.T) {
		f := newSignInFixture(t, provider.OpenAI, p.Unattended, true)
		f.v.second = credentials.ProbeLocked
		f.refused(t, access.SignInLocked)
		if f.v.probes.Load() != 2 {
			t.Fatal("missing recheck")
		}
	})
	t.Run("pinned-primary", func(t *testing.T) {
		f := newSignInFixture(t, provider.OpenAI, p.Unattended, true)
		r := f.admitted(t).Request
		if !r.Unattended || r.ModelSlot != "" || r.ModelChoice != nil || r.AllowRouteChange || r.Model != "fixture" || r.Provider != provider.OpenAI || r.Auth != provider.OAuth || r.AuthBindingID != f.binding ||
			f.v.probes.Load() != 2 || f.external.logins.Load() != 0 || f.external.generations.Load() != 0 || f.v.other.Load() != 0 {
			t.Fatal("route or binding changed")
		}
	})
	t.Run("primary-stop", func(t *testing.T) {
		f := newSignInFixture(t, provider.OpenAI, p.Unattended, true)
		storagecheck.OK(t, f.s.Engine.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", BindingID: f.binding, Source: "response", ObservedAt: time.Now().UTC(), Windows: []quota.Window{{Name: "weekly", UsedPercent: 96}}}))
		_, err := f.s.StartTurn(f.ctx, f.who, f.q)
		if !errors.Is(err, core.ErrPlanLimitStop) || len(f.s.Engine.List()) != 0 || f.external.logins.Load() != 0 {
			t.Fatalf("stop: %v", err)
		}
	})
	t.Run("backend-changed-before-admission", func(t *testing.T) {
		f := newSignInFixture(t, provider.OpenAI, p.Unattended, false)
		f.v.afterProbe = func() { f.s.Engine.SetOAuthBackend(provider.OpenAI, f.external) }
		f.refused(t, access.SignInTransient)
	})
}

func TestDelegatedSubscriptionAttendance(t *testing.T) {
	t.Run("unattended", func(t *testing.T) {
		f := newSignInFixture(t, provider.Anthropic, p.Unattended, false)
		f.refused(t, access.SignInUnverifiable)
		if f.v.probes.Load() != 0 {
			t.Fatal("checked unrelated subscription")
		}
	})
	t.Run("screen", func(t *testing.T) {
		f := newSignInFixture(t, provider.Anthropic, "", false)
		r := f.admitted(t).Request
		if _, err := os.Stat(f.external.executable + ".launched"); err != nil {
			t.Fatal(err)
		}
		if r.Unattended || r.AuthBindingID != "external-binding" || f.external.logins.Load() == 0 || f.external.generations.Load() != 1 || f.v.probes.Load() != 0 {
			t.Fatal("attended login path changed")
		}
	})
}
