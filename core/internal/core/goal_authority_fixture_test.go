package core_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func goalFixtureAuthority(t *testing.T) *control.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "control")
	if err := control.Initialize(path); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

func goalFixtureEngine(t *testing.T, adapter provider.Backend) *core.Engine {
	t.Helper()
	engine, err := newTestEngine(t, t.Context(), core.Config{Directory: t.TempDir(), PolicyRaceExitDelay: new(time.Duration), Control: goalFixtureAuthority(t),
		Credentials: credentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: adapter}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	return engine
}
