package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

type capabilityBackend struct {
	approvalBackend
	hold    <-chan struct{}
	entered chan struct{}
	calls   atomic.Int32
}

func (b *capabilityBackend) Complete(ctx context.Context, _ provider.Input, _ func(string) error) (provider.Turn, error) {
	b.calls.Add(1)
	if b.entered != nil {
		select {
		case b.entered <- struct{}{}:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}
	if b.hold != nil {
		select {
		case <-b.hold:
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}
	return provider.Turn{Text: "scoped result"}, nil
}

type capabilityCredentials struct{}

func (capabilityCredentials) Get(_ context.Context, _ provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	return provider.Credential{Mode: mode, AccessToken: "fixture-only", AccountID: "fixture-account"}, nil
}

type capabilityFixture struct {
	engine   *core.Engine
	store    *control.Store
	host     *httptest.Server
	operator string
	stopped  atomic.Bool
}

func newCapabilityFixture(t *testing.T, backend *capabilityBackend) *capabilityFixture {
	t.Helper()
	store, token := fixtureAuthority(t)
	engine, err := activefixture.New(t, t.Context(), core.Config{Directory: t.TempDir(), Control: store,
		Credentials: capabilityCredentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	f := &capabilityFixture{engine: engine, store: store, operator: token}
	service := server.Server{Engine: engine, Control: store, Stop: func() { f.stopped.Store(true) }}
	f.host = httptest.NewServer(service.Handler())
	t.Cleanup(f.host.Close)
	return f
}

func canonicalTestWorkspace(t *testing.T) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func (f *capabilityFixture) call(t *testing.T, token, method, path string, body any, want int) []byte {
	t.Helper()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, f.host.URL+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := f.host.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	result, readErr := io.ReadAll(response.Body)
	closeErr := response.Body.Close()
	if response.StatusCode != want || readErr != nil || closeErr != nil {
		t.Fatalf("%s %s: status=%d expected=%d body=%s read=%v close=%v",
			method, path, response.StatusCode, want, result, readErr, closeErr)
	}
	if token != "" && strings.Contains(string(result), token) {
		t.Fatal("request credential was reflected in the response")
	}
	return result
}

func (f *capabilityFixture) register(t *testing.T, workspace string, grants ...string) control.Issued {
	t.Helper()
	input := control.Registration{RequestID: "register-" + filepath.Base(workspace), ClientName: "fixture",
		Workspaces: []string{workspace}, Grants: grants, ExpiresAt: time.Now().UTC().Add(time.Hour)}
	data := f.call(t, f.operator, http.MethodPost, "/v1/client-sessions", input, http.StatusCreated)
	var issued control.Issued
	if err := json.Unmarshal(data, &issued); err != nil || issued.Token == "" {
		t.Fatal("client registration did not issue a credential", err)
	}
	return issued
}

func scopedRequest(workspace, id string) core.Request {
	return core.Request{RequestID: id, Provider: provider.OpenAI, Auth: provider.OAuth,
		Model: "fixture", Workspace: workspace, Mode: "work", Prompt: "inspect", MaxTurns: 1, MaxTokens: 100, Timeout: 20}
}

func (f *capabilityFixture) submit(t *testing.T, token string, request core.Request) core.Run {
	t.Helper()
	data := f.call(t, token, http.MethodPost, "/v1/runs", request, http.StatusAccepted)
	var run core.Run
	if err := json.Unmarshal(data, &run); err != nil {
		t.Fatal(err)
	}
	return run
}

func waitCapabilityRun(t *testing.T, engine *core.Engine, id core.RunID) core.Run {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		run, _, changed, err := engine.Snapshot(id, 0)
		if err != nil {
			t.Fatal(err)
		}
		if run.State != core.Running {
			return run
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("scoped run did not settle", ctx.Err())
		}
	}
}
