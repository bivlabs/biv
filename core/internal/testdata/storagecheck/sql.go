package storagecheck

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

func Database(t *testing.T, path string) *sqlite.DB {
	t.Helper()
	OK(t, os.Chmod(filepath.Dir(path), 0700))
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	OK(t, err)
	t.Cleanup(func() { OK(t, db.Close()) })
	return db
}

func CheckAuthSecrets(t *testing.T, path string) {
	t.Helper()
	key := []byte("fake-hmac-key-for-storage-test!!")
	encoded := hex.EncodeToString(key)
	secrets := []string{string(key), encoded, base64.StdEncoding.EncodeToString(key), base64.StdEncoding.EncodeToString([]byte(encoded)), "fixture-access-only", "fixture-token-only", "fixture-refresh-only", "fixture-callback-only", "fixture-state-only", "fixture-verifier-only", "https://fixture.invalid/authorize?state=fixture-state-only"}
	for _, suffix := range []string{"", "-wal"} {
		raw, err := os.ReadFile(path + suffix)
		OK(t, err)
		if len(raw) == 0 {
			t.Fatalf("empty scan target: database%s", suffix)
		}
		for _, secret := range secrets {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatalf("fixture secret found in database%s", suffix)
			}
		}
	}
}

func ProfileDB(t *testing.T, dir string) *sqlite.DB {
	t.Helper()
	return Database(t, filepath.Join(dir, "state.sqlite"))
}
