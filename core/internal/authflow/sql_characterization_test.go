package authflow

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/bivlabs/biv/core/internal/testdata/accessfixture"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func sqlLoginFixture(t *testing.T, root string, db *sqlite.DB) *fixture {
	t.Helper()
	return newFixtureStores(t, root, nil, func(ctx context.Context, c access.Config) (*access.Manager, error) {
		return accessfixture.OpenDB(t, ctx, db, c)
	}, func(ctx context.Context, c Config) (*Manager, error) { return OpenSQL(ctx, db, c) })
}

func TestSQLStorageCharacterization(t *testing.T) {
	runStorageSuite(t, func(t *testing.T, seeded bool) loginFixture {
		root := t.TempDir()
		path := filepath.Join(root, "profile.sqlite")
		db := storagecheck.Database(t, path)
		dir := filepath.Join(root, "logins")
		var original []byte
		var seed diskData
		if seeded {
			original = storagecheck.Install(t, "logins.json", filepath.Join(dir, stateFile))
			legacy, _, err := ReadLegacy(filepath.Join(dir, stateFile))
			storagecheck.OK(t, err)
			seed = *legacy.data
			storagecheck.OK(t, ImportLegacy(t.Context(), db, legacy))
			storagecheck.CheckAuthSecrets(t, path)
			storagecheck.OK(t, db.Close())
			db = storagecheck.Database(t, path)
		}
		observe := func() (sqlStore, diskData) {
			s := sqlStore{db: db}
			d, err := s.load()
			storagecheck.OK(t, err)
			return s, d
		}
		g := storagecheck.Generation{Original: original, Read: func() []byte {
			_, d := observe()
			raw, err := json.Marshal(d)
			storagecheck.OK(t, err)
			storagecheck.CheckAuthSecrets(t, path)
			return raw
		}, Restore: func() { s, _ := observe(); storagecheck.OK(t, s.save(seed)) }}
		return loginFixture{generation: g, load: func() (metadataStore, diskData) {
			s, d := observe()
			file, err := openStore(dir)
			storagecheck.OK(t, err)
			s.owner = file
			return &s, d
		}, boot: func() *fixture { return sqlLoginFixture(t, root, db) }}
	})
}

func TestSQLLoginAbortThenReconcileExactReceipt(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "profile.sqlite")
	db := storagecheck.Database(t, path)
	dir := filepath.Join(root, "logins")
	storagecheck.Install(t, "logins.json", filepath.Join(dir, stateFile))
	legacy, _, err := ReadLegacy(filepath.Join(dir, stateFile))
	storagecheck.OK(t, err)
	d := *legacy.data
	const id = "1111111111111111111111111111111111111111111111111111111111111111"
	tx := &transaction{record: d.Records[id], changed: make(chan struct{})}
	appendTransition(tx, Exchanging, "")
	d.Records[id] = tx.record
	storagecheck.OK(t, ImportLegacy(t.Context(), db, Legacy{data: &d}))
	f := newFixtureStores(t, root, nil, func(ctx context.Context, c access.Config) (*access.Manager, error) {
		return accessfixture.Open(t, ctx, c)
	}, func(ctx context.Context, c Config) (*Manager, error) {
		_, err := c.Access.Change(ctx, access.ChangeInput{
			Provider: provider.OpenAI, Mode: provider.OAuth, Operation: access.Set, RequestID: changeID(id),
			Credential: provider.Credential{Mode: provider.OAuth, AccessToken: "fixture-token-only", RefreshToken: "fixture-refresh-only"},
		})
		if err != nil {
			return nil, err
		}
		return OpenSQL(ctx, db, c)
	})
	info, err := f.m.Info(t.Context(), id)
	storagecheck.OK(t, err)
	if info.State != Completed || info.Result == nil || info.Result.RequestID != changeID(id) {
		t.Fatal("missing proven completion")
	}
	storagecheck.OK(t, f.m.Close())
	storagecheck.OK(t, db.Close())
	db = storagecheck.Database(t, path)
	f.m, err = OpenSQL(t.Context(), db, f.config)
	storagecheck.OK(t, err)
	s := f.m.store.(*sqlStore)
	prior, err := s.load()
	storagecheck.OK(t, err)
	before, err := json.Marshal(prior)
	storagecheck.OK(t, err)
	if prior.Records[id].Info.State != Completed {
		t.Fatal("completion not durable")
	}
	generation := s.generation
	storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TRIGGER authflow_test_abort BEFORE INSERT ON authflow_event WHEN NEW.sequence=2 BEGIN SELECT RAISE(ABORT,'abort replacement'); END`)
		return err
	}))
	if err := s.save(d); !errors.Is(err, ErrRecovery) {
		t.Fatalf("abort: %v", err)
	}
	after, err := s.load()
	storagecheck.OK(t, err)
	raw, err := json.Marshal(after)
	storagecheck.OK(t, err)
	if !bytes.Equal(before, raw) || s.generation != generation {
		t.Fatal("aborted replacement changed login generation")
	}
	storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DROP TRIGGER authflow_test_abort`)
		return err
	}))
	r := d.Records[id]
	r.Info.Browser = "fixture-callback-only"
	r.Events[len(r.Events)-1].Info.Browser = r.Info.Browser
	d.Records[id] = r
	if err := s.save(d); !errors.Is(err, ErrRecovery) {
		t.Fatalf("transient browser field: %v", err)
	}
	storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM authflow_event WHERE login_id=? AND sequence=?`, id, 2)
		return err
	}))
	if _, err := s.load(); !errors.Is(err, ErrRecovery) {
		t.Fatalf("event sequence gap: %v", err)
	}
	storagecheck.CheckAuthSecrets(t, path)
}
