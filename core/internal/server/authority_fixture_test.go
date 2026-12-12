package server_test

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/server"
)

func fixtureAuthority(t *testing.T) (*control.Store, string) {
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
	token, err := control.ReadOperatorToken(path)
	if err != nil {
		t.Fatal(err)
	}
	return store, token
}

func operatorHandler(t *testing.T, engine *core.Engine) http.Handler {
	t.Helper()
	store, token := fixtureAuthority(t)
	handler := (&server.Server{Engine: engine, Control: store}).Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+token)
		handler.ServeHTTP(w, r)
	})
}
