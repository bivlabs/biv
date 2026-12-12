package skills

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func catalogDBPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	storagecheck.OK(t, os.Chmod(dir, 0700))
	return filepath.Join(dir, "catalog.sqlite")
}

func TestSQLCatalogSerializesChanges(t *testing.T) {
	for _, doc := range []string{"state", "folders"} {
		t.Run(doc, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			path := catalogDBPath(t)
			holder, contender := openTestSQLConfig(t, path), openTestSQLConfig(t, path)
			execCatalogSQL(t, contender.db, `PRAGMA busy_timeout = 0`)
			change := func(s sqlConfig, path string, inside func() error) error {
				if doc == "state" {
					return s.update(ctx, func(c *configuration) (bool, error) {
						c.Packs = append(c.Packs, path)
						return true, inside()
					})
				}
				return s.updateFolders(ctx, func(c *folderDecisions) (bool, error) {
					c.Folders[path] = FolderAllowed
					return true, inside()
				})
			}
			err := change(holder, "/first", func() error {
				result := make(chan error, 1)
				go func() {
					result <- change(contender, "/second", func() error {
						return errors.New("competing callback ran before commit")
					})
				}()
				if err := <-result; err == nil || !strings.Contains(err.Error(), "locked") {
					t.Errorf("competing update: got %v, want writer lock", err)
				}
				return nil
			})
			storagecheck.OK(t, err)
			storagecheck.OK(t, change(contender, "/second", func() error { return nil }))
			if doc == "state" {
				state, err := holder.configuration()
				storagecheck.OK(t, err)
				if !slices.Equal(state.Packs, []string{"/first", "/second"}) {
					t.Fatalf("serialized pack roots: %v", state.Packs)
				}
			} else {
				state, err := holder.folderDecisions()
				storagecheck.OK(t, err)
				if len(state.Folders) != 2 || state.Folders["/first"] != FolderAllowed || state.Folders["/second"] != FolderAllowed {
					t.Fatalf("serialized decisions: %v", state.Folders)
				}
			}
		})
	}
}

func TestSQLCatalogAbortedDecisionLeavesNoRecord(t *testing.T) {
	s := openTestSQLConfig(t, catalogDBPath(t))
	execCatalogSQL(t, s.db, `CREATE TRIGGER reject_decision AFTER INSERT ON skills_catalog
		WHEN NEW.name = 'folders' BEGIN SELECT RAISE(FAIL, 'decision refused'); END`)
	err := s.updateFolders(t.Context(), func(c *folderDecisions) (bool, error) {
		c.Folders["/folder"] = FolderAllowed
		return true, nil
	})
	if err == nil || !strings.Contains(err.Error(), "decision refused") {
		t.Fatalf("update: %v", err)
	}
	var count int
	storagecheck.OK(t, s.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM skills_catalog WHERE name = 'folders'`).Scan(&count)
	}))
	if count != 0 {
		t.Fatal("failed write created a folder decision document")
	}
}

func TestSQLCatalogResolvesFolderIdentityWithoutScanning(t *testing.T) {
	s := openTestSQLConfig(t, catalogDBPath(t))
	c := Catalog{UserRoot: t.TempDir(), store: s}
	folder := canonicalDirectory(t)
	alias := filepath.Join(t.TempDir(), "alias")
	storagecheck.OK(t, os.Symlink(folder, alias))
	for _, decision := range []string{FolderUndecided, FolderDeclined, FolderAllowed} {
		if decision != FolderUndecided {
			storagecheck.OK(t, s.updateFolders(t.Context(), func(f *folderDecisions) (bool, error) {
				f.Folders[folder] = decision
				return true, nil
			}))
		}
		want := "folder skills " + decision
		if decision == FolderAllowed {
			want = ""
		}
		if problem, err := c.folderProblem(alias); err != nil || problem != want {
			t.Fatalf("alias for %s: problem %q, error %v", decision, problem, err)
		}
	}
}

func openTestSQLConfig(t *testing.T, path string) sqlConfig {
	t.Helper()
	db := storagecheck.Database(t, path)
	store, err := openSQLConfig(t.Context(), db)
	storagecheck.OK(t, err)
	return store
}

func execCatalogSQL(t *testing.T, db *sqlite.DB, statement string, args ...any) {
	t.Helper()
	storagecheck.OK(t, db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), statement, args...)
		return err
	}))
}

func sqlStorageFixture(t *testing.T) (Catalog, func()) {
	t.Helper()
	legacy, _, err := ReadLegacy(legacyCatalog(t))
	storagecheck.OK(t, err)
	path := catalogDBPath(t)
	store := openTestSQLConfig(t, path)
	storagecheck.OK(t, ImportLegacy(t.Context(), store.db, legacy))
	storagecheck.OK(t, store.db.Close())
	reopened := openTestSQLConfig(t, path)
	return Catalog{UserRoot: t.TempDir(), store: reopened}, func() {
		execCatalogSQL(t, reopened.db, `UPDATE skills_catalog SET body = ? WHERE name = 'folders'`, "")
	}
}

func TestSQLCatalogDoesNotReinitializeDamagedState(t *testing.T) {
	for _, tc := range []struct {
		name, statement string
		missing, marker bool
	}{
		{"missing marker", `DELETE FROM skills_catalog WHERE name = 'marker'`, true, true},
		{"damaged marker", `UPDATE skills_catalog SET body = '' WHERE name = 'marker'`, false, true},
		{"missing state", `DELETE FROM skills_catalog WHERE name = 'state'`, true, false},
		{"damaged state", `UPDATE skills_catalog SET body = '{}' WHERE name = 'state'`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openTestSQLConfig(t, catalogDBPath(t))
			execCatalogSQL(t, s.db, tc.statement)
			if err := s.update(t.Context(), func(*configuration) (bool, error) {
				t.Fatal("change called on damaged state")
				return false, nil
			}); !errors.Is(err, ErrConfiguration) || errors.Is(err, os.ErrNotExist) != tc.missing {
				t.Fatalf("update: %v", err)
			}
			_, err := s.folderDecisions()
			if tc.marker && (!errors.Is(err, ErrConfiguration) || errors.Is(err, os.ErrNotExist) != tc.missing) || !tc.marker && err != nil {
				t.Fatalf("read folder decisions: %v", err)
			}
			if _, err := openSQLConfig(t.Context(), s.db); !errors.Is(err, ErrConfiguration) {
				t.Fatalf("reopen: %v", err)
			}
		})
	}
}
