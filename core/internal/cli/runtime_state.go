package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/ext/extbind"
	"github.com/bivlabs/biv/core/internal/ext/mcpoauth"
	"github.com/bivlabs/biv/core/internal/ext/runtimes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/provider/openai"
	"github.com/bivlabs/biv/core/internal/stateboot"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

type runtimeState struct {
	engine     *core.StateStores
	extensions *extbind.Binder
	auth       *access.Manager
	route      *claudecode.Route
	logins     *authflow.Manager
	db         *sqlite.DB
}

func (s *runtimeState) close() (err error) {
	if s.logins != nil {
		err = s.logins.Close()
	}
	if s.route != nil {
		err = errors.Join(err, s.route.Close())
	}
	if s.auth != nil {
		err = errors.Join(err, s.auth.Close())
	}
	if s.db != nil {
		err = errors.Join(err, s.db.Close())
	}
	return err
}

func openRuntimeState(ctx context.Context, dir, path string, adapters map[provider.Name]provider.Backend) (_ *runtimeState, err error) {
	s := new(runtimeState)
	defer func() {
		if err != nil {
			err = errors.Join(err, s.close())
			err = storageBootError(err)
		}
	}()
	vault := credentials.New(filepath.Join(dir, "credentials"))
	ac := access.Config{Directory: filepath.Join(dir, access.ProfileDirectory),
		Vault: vault, Backends: adapters}
	s.db, err = openActiveDB(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("open state.sqlite: %w", err)
	}
	s.auth, err = access.OpenSQL(ctx, s.db, ac)
	if err != nil {
		return nil, fmt.Errorf("open shared authentication metadata: %w", err)
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	routeDir, bridge := filepath.Join(dir, claudecode.ProfileDirectory), []string{self, "mcp-bridge"}
	routeStore, err := claudecode.OpenSQL(ctx, s.db)
	if err != nil {
		return nil, fmt.Errorf("route settings: %w", err)
	}
	lc := authflow.Config{Directory: filepath.Join(dir, authflow.ProfileDirectory),
		Access: s.auth, Backends: adapters, Redirects: map[provider.Name]string{provider.OpenAI: openai.BrowserRedirectURI},
		OpenURL: authflow.OpenURL}
	s.logins, err = authflow.OpenSQL(ctx, s.db, lc)
	if err != nil {
		return nil, fmt.Errorf("open shared login transaction metadata: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	s.engine, err = stateboot.EngineStores(ctx, s.db, filepath.Join(home, ".agents", "skills"))
	if err != nil {
		return nil, err
	}
	s.extensions, err = openExtensions(ctx, s.db, dir, vault)
	if err != nil {
		return nil, fmt.Errorf("open extension settings: %w", err)
	}
	s.route, err = claudecode.OpenRouteWithStore(ctx, routeDir, bridge, routeStore)
	if err != nil {
		return nil, fmt.Errorf("open subscription route: %w", err)
	}
	return s, nil
}

func openExtensions(ctx context.Context, db *sqlite.DB, dir string, vault *credentials.Vault) (*extbind.Binder, error) {
	runners, err := runtimes.New(dir)
	if err != nil {
		return nil, err
	}
	return extbind.Open(ctx, db, extbind.Options{
		Runtimes: runners, Tokens: mcpoauth.New(vault, authflow.OpenURL),
	})
}
