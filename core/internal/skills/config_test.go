package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func canonicalDirectory(t *testing.T) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRootReloadPersistsReceiptsAndRejectsConflictingMutations(t *testing.T) {
	data, workspace, user, extra := t.TempDir(), canonicalDirectory(t), t.TempDir(), canonicalDirectory(t)
	catalog, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, data), user)
	if err != nil {
		t.Fatal(err)
	}
	first := ReloadRequest{Workspace: workspace, RequestID: "first", ApprovedRoots: []Root{{Scope: "user", Path: extra}}}
	receipt, err := catalog.Reload(t.Context(), first)
	if err != nil || receipt.Revision != 1 {
		t.Fatalf("approval: %+v %v", receipt, err)
	}
	clear := ReloadRequest{Workspace: workspace, RequestID: "clear", ExpectedRevision: 1, ApprovedRoots: []Root{}}
	if _, err := catalog.Reload(t.Context(), clear); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, data), user)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := reopened.Reload(t.Context(), first)
	if err != nil || replay != receipt {
		t.Fatalf("persisted receipt: %+v %v", replay, err)
	}
	report, err := reopened.Check(t.Context(), workspace, "all", nil)
	if err != nil || report.Revision != 2 || len(report.Roots) != 2 {
		t.Fatalf("old retry reapplied roots: %+v %v", report, err)
	}
	changed := first
	changed.ApprovedRoots = []Root{}
	if _, err := reopened.Reload(t.Context(), changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed request ID: %v", err)
	}
	first.RequestID = "stale"
	if _, err := reopened.Reload(t.Context(), first); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	other, err := reopened.Check(t.Context(), canonicalDirectory(t), "all", nil)
	if err != nil || other.Revision != 0 || len(other.Roots) != 2 {
		t.Fatalf("root approval crossed workspace binding: %+v %v", other, err)
	}
}

func TestRootConfigurationMissingOrCorruptFailsClosedWithoutRepair(t *testing.T) {
	for _, fault := range []string{"missing", "directory", "marker", "json", "schema", "oversize", "symlink"} {
		t.Run(fault, func(t *testing.T) {
			dir := legacyCatalog(t)
			data := filepath.Dir(dir)
			path := filepath.Join(dir, stateFile)
			storagecheck.OK(t, os.Remove(filepath.Join(dir, foldersFile)))
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			var broken []byte
			switch fault {
			case "directory":
				if err := os.Remove(filepath.Dir(path)); err != nil {
					t.Fatal(err)
				}
			case "marker":
				broken = []byte(`{"version":1,"workspaces":{}}`)
				if err := os.Remove(filepath.Join(data, "skills-catalog.initialized")); err != nil {
					t.Fatal(err)
				}
			case "json":
				broken = []byte("{")
			case "schema":
				broken = []byte(`{"version":2,"workspaces":{}}`)
			case "oversize":
				broken = make([]byte, maxConfigurationBytes+1)
			case "symlink":
				target := filepath.Join(t.TempDir(), "other.json")
				if err := os.WriteFile(target, []byte(`{"version":1,"workspaces":{}}`), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			if broken != nil {
				if err := os.WriteFile(path, broken, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := ReadLegacy(dir); err == nil {
				t.Fatal("accepted damaged legacy catalog")
			}
			if broken != nil {
				after, err := os.ReadFile(path)
				if err != nil || !reflect.DeepEqual(after, broken) {
					t.Fatalf("corrupt bytes changed: %v", err)
				}
			} else if fault == "missing" || fault == "directory" || fault == "marker" {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("missing file recreated: %v", err)
				}
			}
			if fault == "marker" {
				if _, err := os.Lstat(filepath.Join(data, "skills-catalog.initialized")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("missing initialization marker recreated: %v", err)
				}
			}
		})
	}
}

func TestRootReloadSerializesIndependentCatalogInstances(t *testing.T) {
	data, workspace, user := t.TempDir(), canonicalDirectory(t), t.TempDir()
	first, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, data), user)
	if err != nil {
		t.Fatal(err)
	}
	second, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, data), user)
	if err != nil {
		t.Fatal(err)
	}
	start, results := make(chan struct{}), make(chan error, 2)
	var workers sync.WaitGroup
	for i, catalog := range []Catalog{first, second} {
		workers.Go(func() {
			<-start
			_, err := catalog.Reload(t.Context(), ReloadRequest{Workspace: workspace, RequestID: fmt.Sprintf("concurrent-%d", i), ApprovedRoots: []Root{}})
			results <- err
		})
	}
	close(start)
	workers.Wait()
	close(results)
	successes, conflicts := 0, 0
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrConflict):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("lost mutation: success=%d conflict=%d", successes, conflicts)
	}
}

func TestRootReloadBoundsRetainedReceipts(t *testing.T) {
	catalog, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace := canonicalDirectory(t)
	for i := uint64(0); i < 33; i++ {
		_, err := catalog.Reload(t.Context(), ReloadRequest{Workspace: workspace, RequestID: fmt.Sprintf("change-%d", i), ExpectedRevision: i, ApprovedRoots: []Root{}})
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = catalog.Reload(t.Context(), ReloadRequest{Workspace: workspace, RequestID: "change-0", ApprovedRoots: []Root{}})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expired retry reapplied old roots: %v", err)
	}
}
