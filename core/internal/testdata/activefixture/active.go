package activefixture

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/stateboot"
	"github.com/bivlabs/biv/core/internal/storagemigrate"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/statefixture"
)

func Build(t *testing.T, module string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "biv-core")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(runtime.GOROOT(), "bin/go"), "build", "-o", bin, "./cmd/biv-core")
	cmd.Dir, cmd.Env = module, append(os.Environ(), "GOWORK=off")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fixture executable: %s: %v", b, err)
	}
	return bin
}

func Config(t *testing.T, cfg core.Config, bin string) core.Config {
	t.Helper()
	return WithDatabase(t, cfg, Database(t, cfg.Directory, bin))
}

func Database(t *testing.T, dir, bin string) *sqlite.DB {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "storage-format")); errors.Is(err, os.ErrNotExist) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		ac := filepath.Join(dir, "auth-control")
		if _, err := os.Lstat(filepath.Join(ac, "auth-state.json")); errors.Is(err, os.ErrNotExist) {
			if err := access.CreateEnvelope(ctx, access.Config{Directory: ac, Vault: credentials.New(filepath.Join(dir, "credentials"))}); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.CommandContext(ctx, bin, "--data-dir", dir, "storage", "migrate", "--backup-dir", filepath.Join(t.TempDir(), "backup"))
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("migrate fixture: %s: %v", b, err)
		}
	}
	p, present, err := storagemigrate.ReadPointer(dir)
	if err != nil || !present {
		t.Fatalf("fixture pointer: present=%t err=%v", present, err)
	}
	db, err := sqlite.Open(t.Context(), filepath.Join(dir, "storage", p.Generation, "state.sqlite"), sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func WithDatabase(t *testing.T, cfg core.Config, db *sqlite.DB) core.Config {
	t.Helper()
	state, err := stateboot.EngineStores(t.Context(), db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg.State = state
	return cfg
}

func New(t *testing.T, ctx context.Context, cfg core.Config) (*core.Engine, error) {
	t.Helper()
	if cfg.State == nil {
		cfg.State = statefixture.Stores(t, cfg.Directory)
	}
	return core.New(ctx, cfg)
}
