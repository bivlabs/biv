package access_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/testdata/accessfixture"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestAmbiguousVaultMutationNeverBecomesCommittedFromPresence(t *testing.T) {
	for _, operation := range []string{access.Set, access.Delete} {
		t.Run(operation, func(t *testing.T) {
			v, dir := emptyVault(), controlDirectory(t)
			if operation == access.Delete {
				v.values["openai/api-key"] = provider.Credential{Mode: provider.APIKey, AccessToken: "old"}
			}
			ambiguous := func() error { return errors.New("fixture durability failed after mutation") }
			v.afterSave, v.afterDelete = ambiguous, ambiguous
			m := openManager(t, dir, v, nil)
			before := authStatus(t, m, provider.OpenAI, provider.APIKey)
			input := deleteInput("ambiguous", before.Revision, provider.APIKey)
			if operation == access.Set {
				input = setInput("ambiguous", before.Revision, provider.Credential{Mode: provider.APIKey, AccessToken: "secret-not-in-state"})
			}
			if _, err := m.Change(t.Context(), input); !errors.Is(err, access.ErrRecoveryRequired) {
				t.Fatal("ambiguous write claimed completion", err)
			}
			if _, found, err := m.LookupChange(t.Context(), input.RequestID); found || !errors.Is(err, access.ErrRecoveryRequired) {
				t.Fatal("ambiguous lookup claimed a receipt", err)
			}
			if _, err := m.Change(t.Context(), input); !errors.Is(err, access.ErrRecoveryRequired) {
				t.Fatal("identical retry replayed ambiguous mutation", err)
			}
			if err := m.Close(); err != nil {
				t.Fatal(err)
			}
			m = openManager(t, dir, v, nil)
			if s := authStatus(t, m, provider.OpenAI, provider.APIKey); s.AuthState != access.RecoveryRequired || s.Revision != before.Revision {
				t.Fatal("restart guessed a committed binding from presence")
			}
			if _, found, err := m.LookupChange(t.Context(), input.RequestID); found || !errors.Is(err, access.ErrRecoveryRequired) {
				t.Fatal("restart invented a receipt", err)
			}
			if _, err := m.Change(t.Context(), input); !errors.Is(err, access.ErrRecoveryRequired) {
				t.Fatal("restart replayed ambiguous mutation", err)
			}
			if _, err := m.Get(t.Context(), provider.OpenAI, provider.APIKey); !errors.Is(err, access.ErrRecoveryRequired) {
				t.Fatal("ambiguous binding was used", err)
			}
			if _, _, err := m.Acquire(t.Context(), provider.OpenAI, provider.APIKey, ""); !errors.Is(err, access.ErrRecoveryRequired) {
				t.Fatal("ambiguous binding was leased", err)
			}
			if v.saves.Load()+v.deletes.Load() != 1 || v.loads.Load() != 0 {
				t.Fatal("ambiguous operation was retried or decrypted")
			}
			other, err := m.Status(t.Context(), provider.Anthropic, provider.OAuth)
			if err != nil || other.AuthState != access.NotConfigured {
				t.Fatal("route ambiguity quarantined unrelated state", err)
			}
		})
	}
}

func TestPreparedSnapshotWithoutCommitFailsClosedOnRestart(t *testing.T) {
	v, dir := emptyVault(), controlDirectory(t)
	m := openManager(t, dir, v, nil)
	db := storagecheck.ProfileDB(t, filepath.Dir(dir))
	var prepared access.Snapshot
	v.afterSave = func() error {
		return db.Read(t.Context(), func(tx *sql.Tx) error {
			var pending bool
			err := tx.QueryRow(`SELECT pending,revision,binding_id FROM access_route WHERE route='openai/api-key'`).Scan(&pending, &prepared.Revision, &prepared.BindingID)
			if !pending {
				t.Error("missing durable prepare")
			}
			return err
		})
	}
	input := setInput("prepared", 0, provider.Credential{Mode: provider.APIKey, AccessToken: "fixture-secret"})
	if _, err := m.Change(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM access_receipt WHERE request_id='prepared';UPDATE access_route SET pending=1,configured=0,binding_id=?,revision=?,auth_state='not_configured' WHERE route='openai/api-key'`, prepared.BindingID, prepared.Revision)
		return err
	}))
	m = openManager(t, dir, v, nil)
	if _, found, err := m.LookupChange(t.Context(), input.RequestID); found || !errors.Is(err, access.ErrRecoveryRequired) {
		t.Fatal("prepare promoted to committed receipt", err)
	}
	if _, err := m.Change(t.Context(), input); !errors.Is(err, access.ErrRecoveryRequired) {
		t.Fatal("prepared mutation automatically replayed", err)
	}
	if v.saves.Load() != 1 {
		t.Fatal("vault mutation repeated during recovery")
	}
}

func TestMetadataFailureAfterVaultSuccessDoesNotOverwriteOrConfirm(t *testing.T) {
	v, dir := emptyVault(), controlDirectory(t)
	path := filepath.Join(dir, "auth-state.json")
	m := openManager(t, dir, v, nil)
	corrupt := []byte(`{"version":1,"truncated":`)
	v.afterSave = func() error { return os.WriteFile(path, corrupt, 0600) }
	input := setInput("commit-failed", 0, provider.Credential{Mode: provider.APIKey, AccessToken: "private-key"})
	if _, err := m.Change(t.Context(), input); !errors.Is(err, access.ErrRecoveryRequired) {
		t.Fatal("unproven metadata commit claimed success", err)
	}
	if _, found, err := m.LookupChange(t.Context(), input.RequestID); found || !errors.Is(err, access.ErrRecoveryRequired) {
		t.Fatal("in-memory receipt escaped after commit failed", err)
	}
	if _, err := m.Change(t.Context(), input); !errors.Is(err, access.ErrRecoveryRequired) {
		t.Fatal("failed commit retry claimed success", err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := accessfixture.Open(t, t.Context(), access.Config{Directory: dir, Vault: v}); !errors.Is(err, access.ErrRecoveryRequired) {
		t.Fatal("corrupt store bootstrapped a new identity", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(raw, corrupt) {
		t.Fatal("malformed metadata was overwritten", err)
	}
}

func TestMalformedOrPartialMetadataIsPreserved(t *testing.T) {
	for _, mutation := range []string{"truncated", "trailing", "unknown-field", "duplicate-field", "invalid-version", "invalid-binding", "oversize"} {
		t.Run(mutation, func(t *testing.T) {
			v, dir := emptyVault(), controlDirectory(t)
			v.values["openai/api-key"] = provider.Credential{Mode: provider.APIKey, AccessToken: "fixture"}
			m := openManager(t, dir, v, nil)
			binding := authStatus(t, m, provider.OpenAI, provider.APIKey).BindingID
			if err := m.Close(); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "auth-state.json")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			switch mutation {
			case "truncated":
				raw = raw[:len(raw)-1]
			case "trailing":
				raw = append(raw, '\n')
			case "unknown-field":
				raw = append([]byte(`{"extra":true,`), raw[1:]...)
			case "duplicate-field":
				raw = append([]byte(`{"version":1,`), raw[1:]...)
			case "invalid-version":
				raw = bytes.Replace(raw, []byte(`"version":1`), []byte(`"version":2`), 1)
			case "invalid-binding":
				raw = bytes.Replace(raw, []byte(binding), []byte("bad-binding"), 1)
			case "oversize":
				raw = bytes.Repeat([]byte("x"), (4<<20)+1)
			}
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := accessfixture.Open(t, t.Context(), access.Config{Directory: dir, Vault: v}); !errors.Is(err, access.ErrRecoveryRequired) {
				t.Fatal("malformed metadata was accepted", err)
			}
			preserved, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(raw, preserved) {
				t.Fatal("malformed data was repaired destructively", err)
			}
			if v.loads.Load() != 0 || v.saves.Load() != 0 {
				t.Fatal("malformed store accessed vault secrets")
			}
		})
	}
}

func TestPrivateStoreRejectsLinksSpecialFilesAndConcurrentOwner(t *testing.T) {
	v, dir := emptyVault(), controlDirectory(t)
	m := openManager(t, dir, v, nil)
	if _, err := accessfixture.Open(t, t.Context(), access.Config{Directory: dir, Vault: v}); !errors.Is(err, access.ErrStoreInUse) {
		t.Fatal("concurrent store owner admitted", err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	for _, hazard := range []string{"directory-link", "file-link", "hardlink", "directory-as-file", "permissions"} {
		t.Run(hazard, func(t *testing.T) {
			dir := controlDirectory(t)
			m := openManager(t, dir, v, nil)
			if err := m.Close(); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "auth-state.json")
			switch hazard {
			case "directory-link":
				link := filepath.Join(t.TempDir(), "linked")
				if err := os.Symlink(dir, link); err != nil {
					t.Fatal(err)
				}
				dir = link
			case "file-link":
				target := filepath.Join(dir, "original")
				if err := os.Rename(path, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			case "hardlink":
				if err := os.Link(path, filepath.Join(dir, "alias")); err != nil {
					t.Fatal(err)
				}
			case "directory-as-file":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			case "permissions":
				if err := os.Chmod(path, 0644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := accessfixture.Open(t, t.Context(), access.Config{Directory: dir, Vault: v}); !errors.Is(err, access.ErrUnsafeStore) {
				t.Fatal("unsafe auth state path accepted", err)
			}
		})
	}
}

func TestPresenceDriftAndAmbiguousRefreshRequireRecovery(t *testing.T) {
	t.Run("presence-drift", func(t *testing.T) {
		v, dir := emptyVault(), controlDirectory(t)
		m := openManager(t, dir, v, nil)
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		v.values["openai/api-key"] = provider.Credential{Mode: provider.APIKey, AccessToken: "external"}
		m = openManager(t, dir, v, nil)
		if s := authStatus(t, m, provider.OpenAI, provider.APIKey); s.AuthState != access.RecoveryRequired || s.BindingID != "" || s.Revision != 0 {
			t.Fatal("presence drift invented a new binding")
		}
		if _, err := m.Get(t.Context(), provider.OpenAI, provider.APIKey); !errors.Is(err, access.ErrRecoveryRequired) {
			t.Fatal("unowned drift was used", err)
		}
	})
	t.Run("refresh-write", func(t *testing.T) {
		v, dir := emptyVault(), controlDirectory(t)
		v.values["openai/oauth"] = provider.Credential{Mode: provider.OAuth, AccessToken: "old", RefreshToken: "refresh", ExpiresAt: time.Unix(1, 0)}
		v.afterSave = func() error { return errors.New("fixture ambiguous sync") }
		b := backend{refresh: func(_ context.Context, c provider.Credential) (provider.Credential, error) {
			c.AccessToken, c.RefreshToken, c.ExpiresAt = "rotated", "rotated-refresh", time.Now().Add(time.Hour)
			return c, nil
		}}
		m := openManager(t, dir, v, map[provider.Name]provider.Backend{provider.OpenAI: b})
		before := authStatus(t, m, provider.OpenAI, provider.OAuth)
		if _, err := m.Get(t.Context(), provider.OpenAI, provider.OAuth); !errors.Is(err, access.ErrRecoveryRequired) {
			t.Fatal("ambiguous rotation claimed success", err)
		}
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		m = openManager(t, dir, v, nil)
		if s := authStatus(t, m, provider.OpenAI, provider.OAuth); s.AuthState != access.RecoveryRequired || s.BindingID != before.BindingID || s.Revision != before.Revision || s.LastVerifiedAt != nil {
			t.Fatal("ambiguous refresh changed or verified binding")
		}
		if _, err := m.Get(t.Context(), provider.OpenAI, provider.OAuth); !errors.Is(err, access.ErrRecoveryRequired) {
			t.Fatal("ambiguous rotation was reused", err)
		}
	})
}
