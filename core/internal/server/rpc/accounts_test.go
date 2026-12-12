package rpc_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

type accountBrowser struct {
	mu      sync.Mutex
	active  bool
	id      string
	changed chan struct{}
}

type handoffBackend struct{ provider.Backend }

func (handoffBackend) BeginOAuth(redirect string) (provider.Login, error) {
	return provider.Login{URL: "https://fixture.invalid/authorize", RedirectURI: redirect, State: "state", Verifier: "verifier"}, nil
}

func TestConnectionLoginOpensBrowser(t *testing.T) {
	vault := access.New(new(recordingVault), nil)
	t.Cleanup(func() { _ = vault.Close() })
	root := t.TempDir()
	opened := make(chan string, 3)
	duringOpen := make(chan func(context.Context) error, 1)
	b, err := authflow.OpenSQL(t.Context(), storagecheck.ProfileDB(t, root), authflow.Config{
		Directory: filepath.Join(root, "logins"), Access: vault,
		Backends:  map[provider.Name]provider.Backend{provider.OpenAI: handoffBackend{}},
		Redirects: map[provider.Name]string{provider.OpenAI: "http://localhost:0/callback"},
		OpenURL: func(ctx context.Context, url string) error {
			opened <- url
			select {
			case run := <-duringOpen:
				return run(ctx)
			default:
				return nil
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	a := service.NewAccounts(t.Context(), vault, b, &accountRoute{changed: make(chan struct{})})
	s := bootRecording(t, recordingDir(t), answerRecording{}, vault, flowSettings{accounts: a})
	keys, err := s.store.SetupClient(s.operator, "screen")
	if err != nil {
		t.Fatal(err)
	}
	c := s.dial(t)
	c.initialize(t, keys.Management.Token, p.Version)
	q := p.AuthLoginParams{Provider: "openai", RequestKey: "browser"}
	got := reply[p.AuthLoginResult](t, c, "start", "auth/login", q)
	again := reply[p.AuthLoginResult](t, c, "replay", "auth/login", q)
	if got.Login == "" || got.URL == "" || again != got || len(opened) != 1 || <-opened != got.URL {
		t.Fatal("connection login did not open the returned address exactly once")
	}
	if _, err := b.Cancel(t.Context(), got.Login); err != nil {
		t.Fatal(err)
	}
	q.RequestKey = "ends-during-open"
	info, err := b.Start(t.Context(), keys.Management.Client.ID, authflow.StartRequest{RequestID: q.RequestKey, Provider: provider.OpenAI})
	if err != nil {
		t.Fatal(err)
	}
	duringOpen <- func(ctx context.Context) error {
		_, err := b.Cancel(ctx, info.LoginID)
		return err
	}
	c.send(t, "ended", "auth/login", q)
	if msg := c.receive(t); msg.Error == nil || msg.ID != "ended" || len(opened) != 1 {
		t.Fatal("connection returned a handoff after its login ended")
	}
}

func (b *accountBrowser) Pending() (bool, <-chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.active, b.changed
}

func (b *accountBrowser) set(active bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.active = active
	close(b.changed)
	b.changed = make(chan struct{})
}

func (b *accountBrowser) StartCurrent(_ context.Context, _, key string) (authflow.Info, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.active, b.id = true, "fixture-"+key
	close(b.changed)
	b.changed = make(chan struct{})
	return authflow.Info{LoginID: b.id, State: authflow.AwaitingAuthorization,
		AuthorizationURL: "https://example.invalid/authorize?state=private-fixture"}, nil
}

func (b *accountBrowser) Cancel(_ context.Context, id string) (authflow.Info, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if id != b.id {
		return authflow.Info{}, authflow.ErrNotFound
	}
	b.active = false
	close(b.changed)
	b.changed = make(chan struct{})
	return authflow.Info{LoginID: id, State: authflow.Cancelled}, nil
}

type accountRoute struct {
	mu      sync.Mutex
	enabled bool
	changed chan struct{}
}

func (r *accountRoute) Changed() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.changed
}

func (r *accountRoute) Status(context.Context) claudecode.Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return claudecode.Status{Installed: true, SignedIn: true, Enabled: r.enabled}
}

func (r *accountRoute) set(ctx context.Context, enabled bool) (claudecode.Status, error) {
	r.mu.Lock()
	r.enabled = enabled
	close(r.changed)
	r.changed = make(chan struct{})
	r.mu.Unlock()
	return r.Status(ctx), nil
}

func (r *accountRoute) Enable(ctx context.Context, _ string, terms bool) (claudecode.Status, error) {
	if !terms {
		return claudecode.Status{}, claudecode.ErrTermsNotAccepted
	}
	return r.set(ctx, true)
}

func (r *accountRoute) Disable(ctx context.Context) (claudecode.Status, error) {
	return r.set(ctx, false)
}

type accountsFixture struct {
	flowServer
	management string
	vault      *access.Manager
	browser    *accountBrowser
}

func serveAccounts(t *testing.T) accountsFixture {
	t.Helper()
	vault := access.New(new(recordingVault), nil)
	t.Cleanup(func() {
		if err := vault.Close(); err != nil {
			t.Error(err)
		}
	})
	b := &accountBrowser{changed: make(chan struct{})}
	r := &accountRoute{changed: make(chan struct{})}
	a := service.NewAccounts(t.Context(), vault, b, r)
	s := bootRecording(t, recordingDir(t), answerRecording{}, vault, flowSettings{accounts: a})
	keys, err := s.store.SetupClient(s.operator, "screen")
	if err != nil {
		t.Fatal(err)
	}
	return accountsFixture{s, keys.Management.Token, vault, b}
}

func TestAccountGrants(t *testing.T) {
	f := serveAccounts(t)
	task, manage := f.dial(t), f.dial(t)
	task.initialize(t, f.issued.Token, p.Version)
	manage.initialize(t, f.management, p.Version)
	for _, c := range []peer{task, manage} {
		if got := reply[p.AuthStatusResult](t, c, "status", "auth/status", p.Empty{}); len(got.Providers) != 2 {
			t.Fatal("status must distinguish installed, signed out and absent data")
		}
	}
	deny := func(c peer, method string, params any) {
		t.Helper()
		c.send(t, "deny", method, params)
		if m := c.receive(t); m.Error == nil || m.Error.Code != p.CodeBiv || m.Error.Message != "This operation is not permitted." {
			t.Fatalf("missing grant denial for %s", method)
		}
	}
	deny(task, "auth/login", p.AuthLoginParams{Provider: "openai", RequestKey: "login"})
	deny(task, "auth/cancel", p.AuthCancelParams{Login: "fixture-login", RequestKey: "cancel"})
	deny(task, "auth/logout", p.AuthLogoutParams{Provider: "openai", RequestKey: "logout"})
	deny(manage, "turn/start", p.TurnStartParams{Text: "hello", RequestKey: "submit"})
	readOnly, err := f.store.Register(f.operator, control.Registration{RequestID: "read", ClientName: "reader",
		Workspaces: []string{"/"}, Grants: []string{"read"}, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	readonly := f.dial(t)
	readonly.initialize(t, readOnly.Token, p.Version)
	deny(readonly, "auth/status", p.Empty{})
	deny(readonly, "session/attach", p.AttachParams{})
	q := p.AuthLoginParams{Provider: "anthropic", RequestKey: "claude"}
	manage.send(t, "terms", "auth/login", q)
	if m := manage.receive(t); m.Error == nil || m.Error.Code != p.CodeInvalidParams {
		t.Fatal("route was enabled without accepting terms")
	}
	q.AcceptTerms = true
	reply[p.AuthLoginResult](t, manage, "accept", "auth/login", q)
	state := reply[p.AuthStatusResult](t, task, "read", "auth/status", p.Empty{}).Providers[1]
	if !state.Installed || !state.TermsAccepted || state.State != p.SignedIn {
		t.Fatal("task connection did not see enabled signed-in route")
	}
	state = reply[p.AuthStatusResult](t, manage, "leave", "auth/logout", p.AuthLogoutParams{Provider: "anthropic", RequestKey: "leave"}).Providers[1]
	if state.TermsAccepted || state.State != p.SignedOut || !state.Installed {
		t.Fatal("disconnecting the route must not uninstall the executable")
	}
	q.RequestKey = "sign-back-in"
	reply[p.AuthLoginResult](t, manage, "again", "auth/login", q)
	state = reply[p.AuthStatusResult](t, manage, "replay", "auth/logout", p.AuthLogoutParams{Provider: "anthropic", RequestKey: "leave"}).Providers[1]
	if state.State != p.SignedIn {
		t.Fatal("replaying a delegated logout disabled a later sign-in")
	}
}

func TestAccountExpiredAndLogoutReplay(t *testing.T) {
	f := serveAccounts(t)
	manage := f.dial(t)
	manage.initialize(t, f.management, p.Version)
	expired := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	cred := provider.Credential{Mode: provider.OAuth, AccessToken: "fixture", ExpiresAt: expired}
	if err := f.vault.Save(f.ctx, provider.OpenAI, cred); err != nil {
		t.Fatal(err)
	}
	state := reply[p.AuthStatusResult](t, manage, "read", "auth/status", p.Empty{}).Providers[0]
	if state.State != p.Expired || state.ExpiresAt == nil || !state.ExpiresAt.Equal(expired) {
		t.Fatal("expired account lost its expiry")
	}
	q := p.AuthLogoutParams{Provider: "openai", RequestKey: "disconnect"}
	reply[p.AuthStatusResult](t, manage, "disconnect", "auth/logout", q)
	cred.ExpiresAt = time.Time{}
	if err := f.vault.Save(f.ctx, provider.OpenAI, cred); err != nil {
		t.Fatal(err)
	}
	state = reply[p.AuthStatusResult](t, manage, "retry", "auth/logout", q).Providers[0]
	if state.State != p.SignedIn || state.ExpiresAt != nil {
		t.Fatal("replaying an old logout deleted a later sign-in")
	}
}
