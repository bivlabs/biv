package skills

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func allowFolder(t *testing.T, catalog Catalog, workspace string) {
	t.Helper()
	if _, err := catalog.DecideFolderSkills(t.Context(), workspace, FolderAllowed); err != nil {
		t.Fatal(err)
	}
}

func workspaceIDs(t *testing.T, catalog Catalog, workspace string) []string {
	t.Helper()
	entries, err := catalog.List(t.Context(), workspace, "all")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, entry := range entries {
		if entry.Scope == "workspace" {
			ids = append(ids, entry.ID)
		}
	}
	return ids
}

func TestFolderSkillsLoadOnlyAfterTheFolderIsAllowed(t *testing.T) {
	data, workspace, user := t.TempDir(), canonicalDirectory(t), t.TempDir()
	seed(t, filepath.Join(workspace, ".agents", "skills"), "review", "---\nname: Review\n---\nbody")
	seed(t, filepath.Join(workspace, ".agents", "skills"), "deploy", "deploy")
	seed(t, user, "mine", "user skill")
	catalog, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, data), user)
	if err != nil {
		t.Fatal(err)
	}
	if ids := workspaceIDs(t, catalog, workspace); len(ids) != 0 {
		t.Fatalf("undecided folder loaded its skills: %v", ids)
	}
	if _, err := catalog.Get(t.Context(), workspace, "user", "mine"); err != nil {
		t.Fatalf("user skills depend on the folder decision: %v", err)
	}
	status, err := catalog.FolderSkills(t.Context(), workspace)
	if err != nil || status.Decision != FolderUndecided || status.Count != 2 || status.Folder != workspace ||
		status.Skills[0] != (FolderSkill{ID: "deploy", Name: "deploy"}) || status.Skills[1] != (FolderSkill{ID: "review", Name: "Review"}) {
		t.Fatalf("undecided status: %+v %v", status, err)
	}
	if _, err := catalog.DecideFolderSkills(t.Context(), workspace, FolderDeclined); err != nil {
		t.Fatal(err)
	}
	if ids := workspaceIDs(t, catalog, workspace); len(ids) != 0 {
		t.Fatalf("declined folder loaded its skills: %v", ids)
	}
	allowFolder(t, catalog, workspace)
	reopened, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, data), user)
	if err != nil {
		t.Fatal(err)
	}
	if ids := workspaceIDs(t, reopened, workspace); len(ids) != 2 {
		t.Fatalf("allowed decision did not load the folder's skills after reopening: %v", ids)
	}
	if status, err := reopened.FolderSkills(t.Context(), workspace); err != nil || status.Decision != FolderAllowed {
		t.Fatalf("allowed status: %+v %v", status, err)
	}
	other := canonicalDirectory(t)
	seed(t, filepath.Join(other, ".agents", "skills"), "elsewhere", "x")
	if ids := workspaceIDs(t, reopened, other); len(ids) != 0 {
		t.Fatalf("one folder's decision applied to another: %v", ids)
	}
}

func TestFolderDecisionIsKeyedByTheResolvedPath(t *testing.T) {
	data, workspace, user := t.TempDir(), canonicalDirectory(t), t.TempDir()
	seed(t, filepath.Join(workspace, ".agents", "skills"), "review", "review")
	alias := filepath.Join(canonicalDirectory(t), "alias")
	if err := os.Symlink(workspace, alias); err != nil {
		t.Fatal(err)
	}
	catalog, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, data), user)
	if err != nil {
		t.Fatal(err)
	}
	status, err := catalog.DecideFolderSkills(t.Context(), alias, FolderAllowed)
	if err != nil || status.Folder != workspace || status.Workspace != alias {
		t.Fatalf("alias decision: %+v %v", status, err)
	}
	if ids := workspaceIDs(t, catalog, workspace); len(ids) != 1 {
		t.Fatalf("decision recorded through an alias did not apply to the folder: %v", ids)
	}
}

func TestHomeFolderIsNotAFolderSkillsCase(t *testing.T) {
	home := canonicalDirectory(t)
	user := filepath.Join(home, ".agents", "skills")
	seed(t, user, "mine", "user skill")
	catalog, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()), user)
	if err != nil {
		t.Fatal(err)
	}
	status, err := catalog.FolderSkills(t.Context(), home)
	if err != nil || status.Decision != FolderUserRoot {
		t.Fatalf("home folder status: %+v %v", status, err)
	}
	if _, err := catalog.DecideFolderSkills(t.Context(), home, FolderDeclined); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a decision was recorded for the user root: %v", err)
	}
	if _, err := catalog.Get(t.Context(), home, "user", "mine"); err != nil {
		t.Fatalf("user skills stopped loading in the home folder: %v", err)
	}
}

func TestFolderDecisionsRejectInvalidInputAndCorruptStorage(t *testing.T) {
	data, workspace, user := t.TempDir(), canonicalDirectory(t), t.TempDir()
	catalog, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, data), user)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []struct{ workspace, decision string }{
		{workspace, "undecided"}, {workspace, ""}, {"relative", FolderAllowed},
		{filepath.Join(workspace, "missing"), FolderAllowed},
	} {
		if _, err := catalog.DecideFolderSkills(t.Context(), input.workspace, input.decision); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid decision %+v accepted: %v", input, err)
		}
	}
	if _, err := os.Stat(filepath.Join(data, "skills-catalog", foldersFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused decisions wrote the store: %v", err)
	}
	allowFolder(t, catalog, workspace)
	info, err := os.Stat(filepath.Join(data, "state.sqlite"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("decision store is not private: %v %v", info, err)
	}
	for _, content := range []string{`{"version":1,"folders":{"relative":"allowed"}}`,
		`{"version":1,"folders":{"/x":"maybe"}}`, `{"version":2,"folders":{}}`, `{"version":1}`, `not json`} {
		execCatalogSQL(t, catalog.store.(sqlConfig).db, `UPDATE skills_catalog SET body=? WHERE name='folders'`, content)
		if _, err := catalog.List(t.Context(), workspace, "all"); !errors.Is(err, ErrConfiguration) {
			t.Fatalf("corrupt decisions %s were read: %v", content, err)
		}
	}
}

func TestDataFromBeforeFolderConsentKeepsParsing(t *testing.T) {
	data, workspace, user := t.TempDir(), canonicalDirectory(t), t.TempDir()
	seed(t, filepath.Join(workspace, ".agents", "skills"), "review", "review")
	if err := os.Mkdir(filepath.Join(data, "skills-catalog"), 0700); err != nil {
		t.Fatal(err)
	}
	legacy := `{"version":1,"workspaces":{},"packs":["` + canonicalDirectory(t) + `"]}`
	if err := os.WriteFile(filepath.Join(data, "skills-catalog", "state.json"), []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "skills-catalog.initialized"), []byte(initializedContent), 0600); err != nil {
		t.Fatal(err)
	}
	db := storagecheck.ProfileDB(t, data)
	l, _, err := ReadLegacy(filepath.Join(data, ProfileDirectory))
	storagecheck.OK(t, err)
	storagecheck.OK(t, ImportLegacy(t.Context(), db, l))
	catalog, err := OpenSQL(t.Context(), db, user)
	if err != nil {
		t.Fatal(err)
	}
	status, err := catalog.FolderSkills(t.Context(), workspace)
	if err != nil || status.Decision != FolderUndecided || status.Count != 1 {
		t.Fatalf("store without decisions: %+v %v", status, err)
	}
	if packs, err := catalog.PackRoots(); err != nil || len(packs) != 1 {
		t.Fatalf("legacy pack roots: %v %v", packs, err)
	}
}

func TestCheckReportsWhyAFoldersOwnRootIsNotRead(t *testing.T) {
	workspace := canonicalDirectory(t)
	seed(t, filepath.Join(workspace, ".agents", "skills"), "review", "review")
	catalog, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	selected := []Ref{{Scope: "workspace", ID: "review", SHA256: digest("review")}}
	report, err := catalog.Check(t.Context(), workspace, "all", selected)
	if err != nil || report.Roots[0].Problem != "folder skills undecided" || report.Roots[0].Accessible ||
		report.SelectionChecks[0].Status != "unavailable" || len(report.Entries) != 0 {
		t.Fatalf("undecided check: %+v %v", report, err)
	}
	allowFolder(t, catalog, workspace)
	if report, err := catalog.Check(t.Context(), workspace, "all", selected); err != nil || report.SelectionChecks[0].Status != "match" {
		t.Fatalf("allowed check: %+v %v", report, err)
	}
}
