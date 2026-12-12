package skills

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/bivlabs/biv/core/internal/store/sqlite"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestPluginMigrationPreservesV1DocumentsAndPackBudget(t *testing.T) {
	ctx := t.Context()
	db := storagecheck.Database(t, catalogDBPath(t))
	old, err := catalogMigrations.ReadFile("migrations/0001_catalog.sql")
	storagecheck.OK(t, err)
	storagecheck.OK(t, sqlite.MigrateSet(ctx, db, "skills", fstest.MapFS{"0001_catalog.sql": {Data: old}}))
	state := `{ "version":1,"workspaces":{}, "packs":["/a","/b","/c","/d"] }`
	folders := `{ "version":1,"folders":{"/previous":"declined"} }`
	execCatalogSQL(t, db, `UPDATE skills_catalog SET body=? WHERE name='state'`, state)
	execCatalogSQL(t, db, `INSERT INTO skills_catalog VALUES('folders',?)`, folders)
	c, err := OpenSQL(ctx, db, canonicalDirectory(t))
	storagecheck.OK(t, err)
	packs, err := c.PackRoots()
	if err != nil || !slices.Equal(packs, []string{"/a", "/b", "/c", "/d"}) {
		t.Fatalf("legacy pack state: %v, %v", packs, err)
	}
	if decision, err := c.folderDecision("/previous"); err != nil || decision != FolderDeclined {
		t.Fatalf("legacy folder state: %q, %v", decision, err)
	}
	storagecheck.OK(t, db.Read(ctx, func(tx *sql.Tx) error {
		for name, want := range map[string]string{"state": state, "folders": folders, "marker": initializedContent} {
			body, err := loadDocument(ctx, tx, name)
			if err != nil || !body.Valid || body.String != want {
				return fmt.Errorf("migration changed %s: %v, %w", name, body, err)
			}
		}
		return nil
	}))
	for n := range 16 {
		storagecheck.OK(t, c.SetPluginRoot(ctx, "", fmt.Sprintf("plugin-%d", n), canonicalDirectory(t)))
	}
	if err := c.SetPluginRoot(ctx, "", "overflow", canonicalDirectory(t)); !errors.Is(err, ErrConflict) {
		t.Fatalf("seventeenth plugin root: %v", err)
	}
	if _, err := c.AddPackRoot(ctx, canonicalDirectory(t)); !errors.Is(err, ErrConflict) {
		t.Fatalf("fifth pack root: %v", err)
	}
}

func TestPluginSkillsFollowEnabledProjectAcrossReopen(t *testing.T) {
	ctx := t.Context()
	db := storagecheck.Database(t, catalogDBPath(t))
	user, project, other := canonicalDirectory(t), canonicalDirectory(t), canonicalDirectory(t)
	wide, local := canonicalDirectory(t), canonicalDirectory(t)
	seed(t, wide, "global", "global instructions")
	seed(t, local, "private", "project instructions")
	c, err := OpenSQL(ctx, db, user)
	storagecheck.OK(t, err)
	storagecheck.OK(t, c.SetPluginRoot(ctx, "", "global-plugin", wide))
	storagecheck.OK(t, c.SetPluginRoot(ctx, project, "private-plugin", local))
	c, err = OpenSQL(ctx, db, user)
	storagecheck.OK(t, err)
	list, err := c.List(ctx, project, "all")
	if err != nil || len(list) != 2 || list[0].Scope != "plugin" || list[0].ID != "global" || list[1].ID != "private" {
		t.Fatalf("project catalog: %+v, %v", list, err)
	}
	listed, err := c.List(ctx, other, "plugin")
	if err != nil || len(listed) != 1 || listed[0].ID != "global" {
		t.Fatalf("other catalog: %+v, %v", listed, err)
	}
	if _, err := c.Activate(ctx, other, list[1]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-project activation: %v", err)
	}
	doc, err := c.Activate(ctx, project, list[1])
	if err != nil || doc.Content != "project instructions" {
		t.Fatalf("project activation: %+v, %v", doc, err)
	}
	storagecheck.OK(t, c.SetPluginRoot(ctx, project, "private-plugin", ""))
	if _, err := c.Get(ctx, project, "plugin", "private"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled plugin: %v", err)
	}
}
