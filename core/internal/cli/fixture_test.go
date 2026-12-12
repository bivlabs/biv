package cli_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/cli"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/anthropic"
	"github.com/bivlabs/biv/core/internal/provider/openai"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/accessfixture"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type fixtureVault struct {
	mu     sync.Mutex
	values map[string]provider.Credential
}

func newFixtureVault() *fixtureVault {
	v := &fixtureVault{values: make(map[string]provider.Credential)}
	for _, name := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
			v.values[string(name)+"/"+string(mode)] = provider.Credential{
				Mode: mode, AccessToken: "fixture-access", AccountID: "fixture-account",
			}
			if mode == provider.OAuth {
				value := v.values[string(name)+"/"+string(mode)]
				value.RefreshToken = "fixture-refresh"
				v.values[string(name)+"/"+string(mode)] = value
			}
		}
	}
	return v
}

func (v *fixtureVault) Load(_ context.Context, name provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	c, ok := v.values[string(name)+"/"+string(mode)]
	if !ok {
		return provider.Credential{}, provider.ErrCredentials
	}
	return c, nil
}

func (v *fixtureVault) Save(_ context.Context, name provider.Name, credential provider.Credential) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.values[string(name)+"/"+string(credential.Mode)] = credential
	return nil
}

func (v *fixtureVault) Delete(_ context.Context, name provider.Name, mode provider.AuthMode) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.values, string(name)+"/"+string(mode))
	return nil
}

func (v *fixtureVault) Configured(name provider.Name, mode provider.AuthMode) (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	_, ok := v.values[string(name)+"/"+string(mode)]
	return ok, nil
}

type wireTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (t wireTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	copy := r.Clone(r.Context())
	copy.URL.Scheme, copy.URL.Host = t.target.Scheme, t.target.Host
	copy.Host = r.URL.Host
	return t.base.RoundTrip(copy)
}

type harness struct {
	directory string
	engine    *core.Engine
}

func newHarness(t *testing.T, wire http.HandlerFunc, routes ...server.ClaudeCodeRoute) *harness {
	t.Helper()
	return newHarnessWith(t, withoutModelLookups(wire), func(service *server.Server) {
		if len(routes) > 0 {
			service.ClaudeCode = routes[0]
		}
	})
}

func withoutModelLookups(wire http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && (strings.HasPrefix(r.URL.Path, "/v1/models/") || r.URL.Path == "/backend-api/codex/models") {
			http.NotFound(w, r)
			return
		}
		wire(w, r)
	}
}

func newHarnessWith(t *testing.T, wire http.HandlerFunc, configure func(*server.Server)) *harness {
	t.Helper()
	upstream := httptest.NewServer(wire)
	t.Cleanup(upstream.Close)
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := &http.Client{Transport: wireTransport{target, upstream.Client().Transport}}
	adapters := map[provider.Name]provider.Backend{
		provider.OpenAI: openai.New(httpClient), provider.Anthropic: anthropic.New(httpClient),
	}
	directory, err := os.MkdirTemp("/tmp", "biv-core-test-")
	if err != nil {
		t.Fatal(err)
	}
	listener, release, err := server.Listen(directory)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	if err := control.Initialize(filepath.Join(directory, "control")); err != nil {
		t.Fatal(err)
	}
	authority, err := control.Open(filepath.Join(directory, "control"))
	if err != nil {
		t.Fatal(err)
	}
	auth, err := accessfixture.Open(t, ctx, access.Config{Directory: filepath.Join(directory, "auth-control"),
		Vault: newFixtureVault(), Backends: adapters})
	if err != nil {
		t.Fatal(err)
	}
	engine, err := activefixture.New(t, ctx, core.Config{Directory: directory, Backends: adapters, Credentials: auth, Control: authority})
	if err != nil {
		t.Fatal(err)
	}
	service := server.Server{Engine: engine, Access: auth, Stop: cancel, Control: authority}
	if service.Executable, service.ExecutableSHA256, err = server.CurrentExecutable(); err != nil {
		t.Fatal(err)
	}
	configure(&service)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- service.Serve(ctx, listener, func() error { close(ready); return nil })
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("core listener did not become ready")
	}
	t.Cleanup(func() {
		cancel()
		if err := errors.Join(<-done, engine.Close(), auth.Close(), authority.Close(), release(), os.RemoveAll(directory)); err != nil {
			t.Error(err)
		}
	})
	return &harness{directory: directory, engine: engine}
}

func (h *harness) run(ctx context.Context, args ...string) ([]byte, error) {
	return h.runInput(ctx, "", args...)
}

func (h *harness) runInput(ctx context.Context, input string, args ...string) ([]byte, error) {
	var out, stderr bytes.Buffer
	err := cli.Run(ctx, append([]string{"--data-dir", h.directory}, args...),
		cli.Streams{In: bytes.NewReader([]byte(input)), Out: &out, Err: &stderr})
	return out.Bytes(), err
}
