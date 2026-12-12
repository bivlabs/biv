package core_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/accessfixture"
)

type bindingVault struct {
	mu     sync.Mutex
	values map[string]provider.Credential
}

func (v *bindingVault) Load(_ context.Context, name provider.Name, mode provider.AuthMode) (provider.Credential, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	value, ok := v.values[string(name)+"/"+string(mode)]
	if !ok {
		return provider.Credential{}, provider.ErrCredentials
	}
	return value, nil
}

func (v *bindingVault) Save(_ context.Context, name provider.Name, value provider.Credential) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.values[string(name)+"/"+string(value.Mode)] = value
	return nil
}

func (v *bindingVault) Delete(_ context.Context, name provider.Name, mode provider.AuthMode) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.values, string(name)+"/"+string(mode))
	return nil
}

func (v *bindingVault) Configured(name provider.Name, mode provider.AuthMode) (bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	_, ok := v.values[string(name)+"/"+string(mode)]
	return ok, nil
}

type observedBindings struct {
	*access.Manager
	released chan struct{}
}

func (b *observedBindings) Acquire(ctx context.Context, name provider.Name, mode provider.AuthMode, expected string) (access.Snapshot, func(), error) {
	snapshot, release, err := b.Manager.Acquire(ctx, name, mode, expected)
	if err != nil {
		return snapshot, nil, err
	}
	var once sync.Once
	return snapshot, func() {
		once.Do(func() {
			release()
			b.released <- struct{}{}
		})
	}, nil
}

func boundEngine(t *testing.T, adapter provider.Backend) (*core.Engine, *observedBindings, string) {
	t.Helper()
	directory := t.TempDir()
	backends := map[provider.Name]provider.Backend{provider.OpenAI: adapter}
	vault := &bindingVault{values: map[string]provider.Credential{
		"openai/api-key": {Mode: provider.APIKey, AccessToken: "fixture-before"},
		"openai/oauth":   {Mode: provider.OAuth, AccessToken: "fixture-oauth", RefreshToken: "fixture-refresh", ExpiresAt: time.Now().Add(time.Hour)},
	}}
	manager, err := accessfixture.Open(t, t.Context(), access.Config{Directory: filepath.Join(directory, "auth-control"), Vault: vault, Backends: backends})
	if err != nil {
		t.Fatal(err)
	}
	observed := &observedBindings{Manager: manager, released: make(chan struct{}, 64)}
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: directory, Credentials: observed, Backends: backends,
		PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := errors.Join(engine.Close(), manager.Close()); err != nil {
			t.Error(err)
		}
	})
	return engine, observed, directory
}
