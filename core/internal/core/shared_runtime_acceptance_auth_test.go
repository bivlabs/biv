package core_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/accessfixture"
)

type acceptanceRefreshVault struct {
	bindingVault
	loaded chan struct{}
}

func (v *acceptanceRefreshVault) Load(ctx context.Context, name provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	value, err := v.bindingVault.Load(ctx, name, mode)
	if name == provider.OpenAI && mode == provider.OAuth {
		v.loaded <- struct{}{}
	}
	return value, err
}

type acceptanceRefreshBackend struct {
	backend
	refresh func(context.Context, provider.Credential) (provider.Credential, error)
}

func (b acceptanceRefreshBackend) RefreshOAuth(ctx context.Context, credential provider.Credential) (provider.Credential, error) {
	return b.refresh(ctx, credential)
}

func TestSharedRuntimeAcceptanceRefreshFailureAndStopStayWithinBinding(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entered, reject := make(chan struct{}), make(chan struct{})
	var refreshes, oauthCalls, otherCalls atomic.Int32
	adapter := acceptanceRefreshBackend{
		backend: backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
			if input.Credential.AccountID == "blocked-account" {
				oauthCalls.Add(1)
				return provider.Turn{}, errors.New("expired OAuth reached generation")
			}
			otherCalls.Add(1)
			return provider.Turn{Text: "independent route completed"}, nil
		}},
		refresh: func(ctx context.Context, credential provider.Credential) (provider.Credential, error) {
			if refreshes.Add(1) != 1 || credential.AccountID != "blocked-account" {
				return provider.Credential{}, errors.New("shared refresh duplicated or switched account")
			}
			close(entered)
			select {
			case <-reject:
				return provider.Credential{}, provider.ErrAuthentication
			case <-ctx.Done():
				return provider.Credential{}, ctx.Err()
			}
		},
	}
	vault := &acceptanceRefreshVault{bindingVault: bindingVault{values: map[string]provider.Credential{
		"openai/oauth":    {Mode: provider.OAuth, AccessToken: "synthetic-expired", RefreshToken: "synthetic-refresh", AccountID: "blocked-account", ExpiresAt: time.Unix(1, 0)},
		"openai/api-key":  {Mode: provider.APIKey, AccessToken: "synthetic-key"},
		"anthropic/oauth": {Mode: provider.OAuth, AccessToken: "synthetic-other", AccountID: "unrelated-account", ExpiresAt: time.Now().Add(time.Hour)},
	}}, loaded: make(chan struct{}, 8)}
	directory := t.TempDir()
	backends := map[provider.Name]provider.Backend{provider.OpenAI: adapter, provider.Anthropic: adapter}
	manager, err := accessfixture.Open(t, ctx, access.Config{Directory: filepath.Join(directory, "auth-control"), Vault: vault, Backends: backends})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	bindings := &observedBindings{Manager: manager, released: make(chan struct{}, 8)}
	engine, err := newTestEngine(t, ctx, core.Config{Directory: directory, Credentials: bindings, Backends: backends,
		ModelConcurrency: core.ModelConcurrency{Total: 1, PerWorkspace: 1, PerAuthRoute: 1}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	first, second := request(t), request(t)
	first.RequestID, first.Auth = "refresh-stop", provider.OAuth
	second.RequestID, second.Auth = "refresh-fail", provider.OAuth
	runA, err := engine.Submit(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("synthetic refresh did not enter", ctx.Err())
	}
	runB, err := engine.Submit(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case <-vault.loaded:
		case <-ctx.Done():
			t.Fatal("both workspace sessions did not request credentials", ctx.Err())
		}
	}
	before, err := manager.Status(ctx, provider.OpenAI, provider.OAuth)
	if err != nil || before.ActiveUses != 2 || before.BindingID == "" ||
		runA.Request.AuthBindingID != before.BindingID || runB.Request.AuthBindingID != before.BindingID ||
		runA.SessionID == runB.SessionID || runA.Request.Workspace == runB.Request.Workspace {
		t.Fatalf("independent sessions did not share exactly one binding: %+v %v", before, err)
	}
	if snapshot := engine.ModelScheduling(""); len(snapshot.Active)+len(snapshot.Waiting) != 0 {
		t.Fatal("OAuth refresh wait consumed model scheduling capacity")
	}
	if err := engine.Cancel(runA.ID); err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, runA.ID); final.State != core.Cancelled {
		t.Fatal("explicit stop did not cancel its refresh observer", final)
	}
	for _, route := range []struct {
		name provider.Name
		mode provider.AuthMode
	}{
		{provider.OpenAI, provider.APIKey},
		{provider.Anthropic, provider.OAuth},
	} {
		input := request(t)
		input.RequestID = "independent-" + string(route.name)
		input.Provider, input.Auth = route.name, route.mode
		run, err := engine.Submit(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		if final := completed(t, engine, run.ID); final.State != core.Completed {
			t.Fatal("unrelated route could not complete while refresh was held", final)
		}
	}
	if active, _, err := engine.Status(runB.ID); err != nil || active.State != core.Running {
		t.Fatal("stopping one observer cancelled the shared refresh or second run", active, err)
	}
	close(reject)
	if final := completed(t, engine, runB.ID); final.State != core.Failed ||
		!strings.Contains(final.Error, provider.ErrAuthentication.Error()) {
		t.Fatal("refresh rejection did not remain an authentication failure", final)
	}
	for range 4 {
		select {
		case <-bindings.released:
		case <-ctx.Done():
			t.Fatal("terminal session retained its binding lease", ctx.Err())
		}
	}
	after, err := manager.Status(ctx, provider.OpenAI, provider.OAuth)
	if err != nil || after.BindingID != before.BindingID || after.Revision != before.Revision ||
		after.AuthState != access.ReauthRequired || after.ActiveUses != 0 {
		t.Fatalf("rejection changed account identity or failed to release uses: %+v %v", after, err)
	}
	if _, err := manager.Get(ctx, provider.OpenAI, provider.OAuth); !errors.Is(err, provider.ErrAuthentication) {
		t.Fatal("failed binding was silently refreshed or replaced", err)
	}
	replayed, err := engine.Submit(ctx, second)
	if err != nil || replayed.ID != runB.ID || replayed.State != core.Failed {
		t.Fatal("failed request replay became a fresh successful admission", replayed, err)
	}
	if refreshes.Load() != 1 || oauthCalls.Load() != 0 || otherCalls.Load() != 2 {
		t.Fatalf("unexpected fallback or duplicated refresh: refresh=%d blocked=%d unrelated=%d",
			refreshes.Load(), oauthCalls.Load(), otherCalls.Load())
	}
}
