package cli_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/accessfixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

type loginBackend struct {
	started    chan provider.Login
	exchanging chan struct{}
	release    chan struct{}
	exchanges  atomic.Int32
}

func newLoginBackend() *loginBackend {
	return &loginBackend{started: make(chan provider.Login, 1), exchanging: make(chan struct{}), release: make(chan struct{})}
}

func (b *loginBackend) BeginOAuth(redirect string) (provider.Login, error) {
	login := provider.Login{URL: "https://fixture.invalid/authorize", RedirectURI: redirect,
		State: "expected-state", Verifier: strings.Repeat("v", 43)}
	b.started <- login
	return login, nil
}

func (b *loginBackend) ExchangeOAuth(ctx context.Context, login provider.Login, code string) (provider.Credential, error) {
	if b.exchanges.Add(1) != 1 || login.State != "expected-state" || code != "private-callback-code" {
		return provider.Credential{}, provider.ErrInvalidInput
	}
	close(b.exchanging)
	select {
	case <-b.release:
		return provider.Credential{Mode: provider.OAuth, AccessToken: "private-login-token", RefreshToken: "private-refresh-token",
			AccountID: "fixture-account", ExpiresAt: time.Now().Add(time.Hour)}, nil
	case <-ctx.Done():
		return provider.Credential{}, ctx.Err()
	}
}

func (*loginBackend) Complete(context.Context, provider.Input, func(string) error) (provider.Turn, error) {
	return provider.Turn{}, errors.New("login must not invoke a model")
}

func (*loginBackend) RefreshOAuth(context.Context, provider.Credential) (provider.Credential, error) {
	return provider.Credential{}, errors.New("login must not refresh a previous credential")
}

func loginService(t *testing.T, backend *loginBackend) string {
	t.Helper()
	directory, err := os.MkdirTemp("/tmp", "core-login-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	if err := control.Initialize(filepath.Join(directory, "control")); err != nil {
		t.Fatal(err)
	}
	authority, err := control.Open(filepath.Join(directory, "control"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	backends := map[provider.Name]provider.Backend{provider.OpenAI: backend}
	auth, err := accessfixture.Open(t, ctx, access.Config{Directory: filepath.Join(directory, "auth-control"),
		Vault: newFixtureVault(), Backends: backends})
	if err != nil {
		t.Fatal(err)
	}
	logins, err := authflow.OpenSQL(ctx, storagecheck.ProfileDB(t, t.TempDir()), authflow.Config{Directory: filepath.Join(directory, "auth-logins"), Access: auth,
		Backends: backends, Redirects: map[provider.Name]string{provider.OpenAI: "http://localhost:0/auth/callback"}})
	if err != nil {
		t.Fatal(err)
	}
	listener, release, err := server.Listen(directory)
	if err != nil {
		t.Fatal(err)
	}
	service := server.Server{Access: auth, Control: authority, Logins: logins, Stop: cancel}
	host := &http.Server{Handler: service.Handler(), ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- host.Serve(listener) }()
	t.Cleanup(func() {
		cancel()
		closeErr := errors.Join(logins.Close(), host.Close(), auth.Close(), authority.Close())
		serveErr := <-done
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
		if err := errors.Join(closeErr, serveErr, release()); err != nil {
			t.Error(err)
		}
	})
	return directory
}
