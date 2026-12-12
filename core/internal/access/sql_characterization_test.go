package access_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestSQLStorageCharacterization(t *testing.T) {
	runStorageSuite(t, func(t *testing.T, v access.Vault) accessFixture {
		dir := controlDirectory(t)
		file := filepath.Join(dir, "auth-state.json")
		original := storagecheck.Install(t, "auth-state.json", file)
		path := filepath.Join(t.TempDir(), "profile.sqlite")
		db := storagecheck.Database(t, path)
		config := access.Config{Directory: dir, Vault: v}
		legacy, _, err := access.ReadLegacy(file)
		storagecheck.OK(t, err)
		storagecheck.OK(t, access.ImportLegacy(t.Context(), db, legacy))
		m, err := access.OpenSQL(t.Context(), db, config)
		storagecheck.OK(t, err)
		storagecheck.CheckAuthSecrets(t, path)
		storagecheck.OK(t, m.Close())
		storagecheck.OK(t, db.Close())
		db = storagecheck.Database(t, path)
		m, err = access.OpenSQL(t.Context(), db, config)
		storagecheck.OK(t, err)
		t.Cleanup(func() {
			storagecheck.CheckAuthSecrets(t, path)
			storagecheck.OK(t, m.Close())
			raw, err := os.ReadFile(file)
			storagecheck.OK(t, err)
			if !bytes.Equal(raw, original) {
				t.Error("SQL changed the key envelope")
			}
		})
		return accessFixture{manager: m, generation: access.SQLGenerationForTest(t, m), inspect: func(raw []byte) storedObservations {
			var d storedObservations
			storagecheck.OK(t, json.Unmarshal(raw, &d))
			var envelope struct{ Key string }
			storagecheck.OK(t, json.Unmarshal(original, &envelope))
			d.Key = envelope.Key
			return d
		}}
	})
}

func TestSQLAccessAbortedSaveAndMissingKey(t *testing.T) {
	dir := controlDirectory(t)
	file := filepath.Join(dir, "auth-state.json")
	storagecheck.Install(t, "auth-state.json", file)
	path := filepath.Join(t.TempDir(), "profile.sqlite")
	db := storagecheck.Database(t, path)
	v := emptyVault()
	v.values["openai/oauth"] = provider.Credential{Mode: provider.OAuth, AccessToken: "fixture-access-only", RefreshToken: "fixture-refresh-only"}
	config := access.Config{Directory: dir, Vault: v}
	legacy, _, err := access.ReadLegacy(file)
	storagecheck.OK(t, err)
	storagecheck.OK(t, access.ImportLegacy(t.Context(), db, legacy))
	m, err := access.OpenSQL(t.Context(), db, config)
	storagecheck.OK(t, err)
	defer m.Close()
	g := access.SQLGenerationForTest(t, m)
	prior := g.Read()
	storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TRIGGER access_test_abort BEFORE INSERT ON access_request WHEN NEW.request_id='abort' BEGIN SELECT RAISE(ABORT,'abort replacement'); END`)
		return err
	}))
	_, err = m.Change(t.Context(), deleteInput("abort", 1, provider.OAuth))
	if !errors.Is(err, access.ErrRecoveryRequired) || v.deletes.Load() != 0 {
		t.Fatalf("aborted prepare reached vault: %v", err)
	}
	if !bytes.Equal(prior, g.Read()) {
		t.Fatal("aborted replacement changed access metadata")
	}
	storagecheck.OK(t, m.Close())
	storagecheck.OK(t, os.Remove(file))
	again, err := access.OpenSQL(t.Context(), db, config)
	if again != nil || !errors.Is(err, access.ErrRecoveryRequired) {
		t.Fatalf("missing key: %v", err)
	}
	if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("key envelope was recreated")
	}
	storagecheck.CheckAuthSecrets(t, path)
}
