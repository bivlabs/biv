package service

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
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
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

type remindVault struct{ access.Vault }

func (remindVault) Configured(name provider.Name, mode provider.AuthMode) (bool, error) {
	return name == provider.OpenAI && mode == provider.OAuth, nil
}

func (remindVault) Load(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture"}, nil
}

func (v remindVault) Probe(_ context.Context, name provider.Name, mode provider.AuthMode) credentials.ProbeResult {
	if ok, _ := v.Configured(name, mode); ok {
		return credentials.ProbeResult{State: credentials.ProbeUsable}
	}
	return credentials.ProbeResult{State: credentials.ProbeAbsent}
}

type remindBackend struct {
	provider.Backend
	write  atomic.Bool
	fail   atomic.Pointer[error]
	mu     sync.Mutex
	offers map[string][]string
}

func (b *remindBackend) Complete(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	b.mu.Lock()
	if _, seen := b.offers[in.RunID]; !seen {
		names := []string{}
		for _, tool := range in.Tools {
			names = append(names, tool.Name)
		}
		b.offers[in.RunID] = names
	}
	b.mu.Unlock()
	if err := b.fail.Load(); err != nil {
		return provider.Turn{}, *err
	}
	if !b.write.Load() {
		return provider.Turn{Text: "Done."}, nil
	}
	call := provider.ToolCall{ID: "brief", Name: "set_brief", Arguments: []byte(`{"kind":"change","scale":"small_change","goal":"replace file","for_whom":"requester","done_when":["saved"],"files_estimate":1}`)}
	for _, m := range in.Messages {
		switch m.ToolCallID {
		case "brief":
			call = provider.ToolCall{ID: "replace", Name: "write_file", Arguments: []byte(`{"path":".zshrc","content":"new"}`)}
		case "replace":
			return provider.Turn{Text: "Done."}, nil
		}
	}
	return provider.Turn{ToolCalls: []provider.ToolCall{call}}, nil
}

func (b *remindBackend) offered(id core.RunID) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.offers[string(id)]
}

type remindLife struct {
	ctx       context.Context
	dir, ws   string
	clock     atomic.Int64
	authority *control.Store
	operator  control.Principal
	who       control.Principal
	backend   *remindBackend
	creds     []*access.Manager
	e         *core.Engine
	store     *reminders.Store
	s         *Threads
	thread    p.ThreadID
	first     core.Run
}

func newRemindLife(t *testing.T) *remindLife {
	t.Helper()
	f := &remindLife{backend: &remindBackend{offers: map[string][]string{}}}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	f.ctx = ctx
	t.Cleanup(func() {
		for _, m := range f.creds {
			storagecheck.OK(t, m.Close())
		}
	})
	f.clock.Store(time.Now().UTC().Truncate(time.Minute).UnixNano())
	controlDir := filepath.Join(t.TempDir(), "control")
	storagecheck.OK(t, control.Initialize(controlDir))
	var err error
	f.authority, err = control.Open(controlDir)
	storagecheck.OK(t, err)
	t.Cleanup(func() { storagecheck.OK(t, f.authority.Close()) })
	token, err := control.ReadOperatorToken(controlDir)
	storagecheck.OK(t, err)
	f.operator, err = f.authority.Authenticate(token)
	storagecheck.OK(t, err)
	reg, err := f.authority.Register(f.operator, control.Registration{RequestID: "screen", ClientName: "screen",
		Workspaces: []string{"/"}, Grants: []string{"submit", "read", "write", "exec"}, ExpiresAt: time.Now().Add(time.Hour)})
	storagecheck.OK(t, err)
	f.who, err = f.authority.Authenticate(reg.Token)
	storagecheck.OK(t, err)
	f.ws, err = filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	f.dir = t.TempDir()
	f.open(t)
	t.Cleanup(func() { storagecheck.OK(t, f.store.Close()) })
	t.Cleanup(func() { storagecheck.OK(t, f.e.Close()) })
	_, err = f.e.Roster.SetDefault(ctx, &modelroster.Default{Provider: "openai", Auth: "oauth", Model: "fixture"})
	storagecheck.OK(t, err)
	screen := WithAttendanceConnection(ctx, f.who)
	thread, err := f.s.Start(screen, f.who, p.ThreadStartParams{RequestKey: "reserve", Workspace: f.ws, Attendance: p.Unattended})
	storagecheck.OK(t, err)
	f.thread = thread.Thread.ID
	turn, err := f.s.StartTurn(screen, f.who, p.TurnStartParams{Thread: f.thread, RequestKey: "turn", Text: "hello", Attendance: p.Unattended})
	storagecheck.OK(t, err)
	f.first = remindSettled(t, ctx, f.e, core.RunID(turn.Turn.ID))
	if f.first.State != core.Completed || f.first.Request.AuthBindingID == "" || !slices.Contains(f.backend.offered(f.first.ID), "set_reminder") {
		t.Fatalf("first turn: state %s, binding %q, offered %v", f.first.State, f.first.Request.AuthBindingID, f.backend.offered(f.first.ID))
	}
	return f
}

func (f *remindLife) open(t *testing.T) {
	t.Helper()
	var err error
	f.store, err = reminders.Open(f.dir)
	storagecheck.OK(t, err)
	creds := access.New(remindVault{}, nil)
	f.creds = append(f.creds, creds)
	_, err = creds.Status(f.ctx, provider.OpenAI, provider.OAuth)
	storagecheck.OK(t, err)
	f.e, err = activefixture.New(t, f.ctx, core.Config{Directory: f.dir, Credentials: creds, Control: f.authority,
		Clock: f.now, Reminders: f.store, Backends: map[provider.Name]provider.Backend{provider.OpenAI: f.backend}})
	storagecheck.OK(t, err)
	f.s = NewThreads(f.e, present.English)
}

func (f *remindLife) now() time.Time { return time.Unix(0, f.clock.Load()).UTC() }

func (f *remindLife) set(at time.Time) { f.clock.Store(at.UnixNano()) }

func (f *remindLife) runner(t *testing.T) *ReminderRunner {
	return newReminderRunner(f.s, f.store, f.authority, f.now, func(err error) { t.Errorf("reminder runner: %v", err) })
}

func (f *remindLife) add(t *testing.T, first, setAt time.Time, repeat reminders.Repeat) reminders.Entry {
	t.Helper()
	e, err := f.store.Add(reminders.Draft{Workspace: f.ws, Conversation: string(f.thread), Words: "check the build",
		First: first, Zone: "Asia/Seoul", Recurrence: reminders.Recurrence{Repeat: repeat}}, setAt)
	storagecheck.OK(t, err)
	return e
}

func (f *remindLife) entry(t *testing.T, id string) reminders.Entry {
	t.Helper()
	list, err := f.store.List(f.ws)
	storagecheck.OK(t, err)
	for _, e := range list {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("reminder %s is not live", id)
	return reminders.Entry{}
}

func (f *remindLife) sweep(t *testing.T, r *ReminderRunner) time.Time {
	t.Helper()
	wake, _, err := r.sweep(f.ctx)
	storagecheck.OK(t, err)
	return wake
}

func (f *remindLife) reminderRuns(t *testing.T) []core.Run {
	t.Helper()
	var runs []core.Run
	for _, r := range f.e.List() {
		if r.Request.Reminder != nil {
			runs = append(runs, remindSettled(t, f.ctx, f.e, r.ID))
		}
	}
	return runs
}

func remindSettled(t *testing.T, ctx context.Context, e *core.Engine, id core.RunID) core.Run {
	t.Helper()
	for {
		run, changed, err := e.Status(id)
		storagecheck.OK(t, err)
		if run.State != core.Running && run.State != core.NeedsAnswer && run.State != core.AnswerReady {
			return run
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("run %s did not settle: %v", id, ctx.Err())
		}
	}
}
