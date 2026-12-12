package service_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

type signInBackend struct {
	provider.Backend
	calls atomic.Int32
	url   string
}

func (b *signInBackend) BeginOAuth(redirect string) (provider.Login, error) {
	return provider.Login{URL: b.url, RedirectURI: redirect, State: "fixture", Verifier: "fixture"}, nil
}

func (b *signInBackend) Complete(context.Context, provider.Input, func(string) error) (provider.Turn, error) {
	b.calls.Add(1)
	return provider.Turn{}, provider.ErrInvalidInput
}

type failedExchange struct {
	service.BrowserLogins
	code string
}

func (x failedExchange) StartCurrent(context.Context, string, string) (authflow.Info, error) {
	return authflow.Info{AuthorizationURL: x.code, State: authflow.Failed}, errors.New(x.code)
}

type signedOutVault struct{ access.Vault }

func (signedOutVault) Configured(provider.Name, provider.AuthMode) (bool, error) { return false, nil }

type privateRoute struct {
	service.AccountRoute
	detail string
}

func (r privateRoute) Status(context.Context) claudecode.Status {
	return claudecode.Status{Installed: true, Version: r.detail, TermsNotice: r.detail}
}
func (r privateRoute) Changed() <-chan struct{} { return nil }
func (r privateRoute) Enable(context.Context, string, bool) (claudecode.Status, error) {
	return claudecode.Status{}, fmt.Errorf("%w: %s", core.ErrInvalid, r.detail)
}

func TestSignInNeverBecomesTurnData(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const marker = "fixture-private/?+43"
	forms := []string{marker, url.QueryEscape(marker), base64.StdEncoding.EncodeToString([]byte(marker)), base64.RawURLEncoding.EncodeToString([]byte(marker))}
	detail := strings.Join(forms, " ")
	address := "https://fixture.invalid/authorize?state=" + forms[1]
	backend := &signInBackend{url: address}
	backends := map[provider.Name]provider.Backend{provider.OpenAI: backend}
	vault := access.New(signedOutVault{}, backends)
	defer vault.Close()
	dir := t.TempDir()
	opened := 0
	manager, err := authflow.OpenSQL(ctx, storagecheck.ProfileDB(t, dir), authflow.Config{
		Directory: filepath.Join(dir, "logins"), Access: vault, Backends: backends,
		Redirects: map[provider.Name]string{provider.OpenAI: "http://127.0.0.1:0/callback"},
		OpenURL: func(_ context.Context, got string) error {
			if got != address {
				t.Fatal("wrong private handoff")
			}
			opened++
			return errors.New(detail)
		},
	})
	storagecheck.OK(t, err)
	defer manager.Close()
	engine, err := activefixture.New(t, ctx, core.Config{Directory: t.TempDir(), Credentials: vault, Backends: backends})
	storagecheck.OK(t, err)
	defer engine.Close()
	store, operator := legacyPrincipal(t)
	keys, err := store.SetupClient(operator, "screen")
	storagecheck.OK(t, err)
	owner, err := store.Authenticate(keys.Management.Token)
	storagecheck.OK(t, err)
	threads := service.NewThreads(engine, present.English)
	ws, err := filepath.EvalSymlinks(t.TempDir())
	storagecheck.OK(t, err)
	thread, err := threads.Start(ctx, operator, p.ThreadStartParams{Workspace: ws, RequestKey: "reserve"})
	storagecheck.OK(t, err)
	accounts := service.NewAccounts(ctx, vault, manager, privateRoute{detail: detail})
	var notices bytes.Buffer
	defer accounts.Close()
	storagecheck.OK(t, accounts.Observe(func(state p.AuthState) error { return json.NewEncoder(&notices).Encode(state) }))
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	handoff, err := accounts.Login(ctx, owner, p.AuthLoginParams{Provider: "openai", RequestKey: "connect"})
	storagecheck.OK(t, err)
	if opened != 1 || handoff.URL != address || handoff.Login == "" {
		t.Fatal("missing live management handoff")
	}
	_, err = accounts.Cancel(ctx, owner, p.AuthCancelParams{Login: handoff.Login, RequestKey: "cancel"})
	storagecheck.OK(t, err)
	info, events, _, err := manager.Events(ctx, handoff.Login, 0)
	storagecheck.OK(t, err)
	if info.State != authflow.Cancelled || len(events) == 0 {
		t.Fatal("missing terminal callback receipt")
	}
	result, failure := accounts.Login(ctx, owner, p.AuthLoginParams{Provider: "anthropic", RequestKey: "route", AcceptTerms: true})
	if !errors.Is(failure, core.ErrInvalid) {
		t.Fatal("lost error classification")
	}
	broken := service.NewAccounts(ctx, vault, failedExchange{manager, detail}, privateRoute{})
	partial, exchangeErr := broken.Login(ctx, owner, p.AuthLoginParams{Provider: "openai", RequestKey: "broken"})
	broken.Close()
	if exchangeErr == nil || partial != (p.AuthLoginResult{}) {
		t.Fatal("failed exchange returned a handoff")
	}
	status, err := accounts.Status(ctx, owner, p.Empty{})
	storagecheck.OK(t, err)
	if len(status.Providers) != 2 || status.Providers[0].State != p.SignedOut || status.Providers[1].State != p.SignedOut {
		t.Fatal("wrong account state")
	}
	cut, err := threads.Cut(ctx, operator, thread.Thread.ID)
	storagecheck.OK(t, err)
	history, err := threads.Read(ctx, operator, p.ThreadReadParams{Thread: thread.Thread.ID}, cut)
	storagecheck.OK(t, err)
	export, err := threads.Export(ctx, operator, cut)
	storagecheck.OK(t, err)
	runs := engine.List()
	if len(runs) != 0 || len(cut.Runs) != 0 || len(export) != 0 || backend.calls.Load() != 0 {
		t.Fatal("account operation created turn data")
	}
	accounts.Close()
	for name, value := range map[string]any{"receipt": info, "events": events, "notifications": notices.String(),
		"status": status, "failure": failure.Error(), "result": result, "logs": logs.String(),
		"exchange error": exchangeErr.Error(), "conversation": history, "journals": runs, "export": export} {
		raw, err := json.Marshal(value)
		storagecheck.OK(t, err)
		for _, pattern := range forms {
			if bytes.Contains(raw, []byte(pattern)) {
				t.Errorf("private bytes in %s", name)
			}
		}
	}
}
