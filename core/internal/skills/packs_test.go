package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestPackRootsPersistAndListInEveryWorkspace(t *testing.T) {
	data, user := t.TempDir(), canonicalDirectory(t)
	first, second := canonicalDirectory(t), canonicalDirectory(t)
	pack := canonicalDirectory(t)
	seed(t, pack, "alpha", "---\nname: \"alpha\"\ndescription: \"Pick when alpha: quoted\"\n---\nalpha body")
	seed(t, pack, "beta", "---\nname: \"beta\"\ndescription: \"Pick for beta\"\n---\nbeta body")
	seed(t, user, "gamma", "user body")
	catalog, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, data), user)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(canonicalDirectory(t), "link")
	if err := os.Symlink(pack, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"relative", pack + "/", link, filepath.Join(pack, "absent")} {
		if _, err := catalog.AddPackRoot(t.Context(), path); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%q registered: %v", path, err)
		}
	}
	for range 2 {
		packs, err := catalog.AddPackRoot(t.Context(), pack)
		if err != nil || !slices.Equal(packs, []string{pack}) {
			t.Fatalf("register pack: %v %v", packs, err)
		}
	}
	reopened, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, data), user)
	if err != nil {
		t.Fatal(err)
	}
	if packs, err := reopened.PackRoots(); err != nil || !slices.Equal(packs, []string{pack}) {
		t.Fatalf("pack roots not persisted: %v %v", packs, err)
	}
	for _, workspace := range []string{first, second} {
		listed, err := reopened.List(t.Context(), workspace, "pack")
		if err != nil || len(listed) != 2 || listed[0].ID != "alpha" || listed[1].ID != "beta" {
			t.Fatalf("pack listing in %s: %+v %v", workspace, listed, err)
		}
		for _, descriptor := range listed {
			if descriptor.Scope != "pack" || !descriptor.Available || descriptor.SHA256 == "" {
				t.Fatalf("pack descriptor: %+v", descriptor)
			}
		}
		all, err := reopened.List(t.Context(), workspace, "all")
		if err != nil || len(all) != 3 || all[0].Scope != "user" || all[1].Scope != "pack" || all[2].Scope != "pack" {
			t.Fatalf("scope order: %+v %v", all, err)
		}
	}
	doc, err := reopened.Get(t.Context(), first, "pack", "alpha")
	if err != nil || !strings.HasSuffix(doc.Content, "alpha body") || doc.Description != "Pick when alpha: quoted" {
		t.Fatalf("pack document: %+v %v", doc, err)
	}
	ref := Ref{Scope: "pack", ID: "alpha", SHA256: doc.SHA256}
	if resolved, err := reopened.Resolve(t.Context(), second, []Ref{ref}); err != nil || resolved[0].Path != doc.Path {
		t.Fatalf("pack reference: %+v %v", resolved, err)
	}
	if metadata, err := SelectionMetadata(doc); err != nil || metadata.Description != "Pick when alpha: quoted" {
		t.Fatalf("quoted pack description: %+v %v", metadata, err)
	}
	if activated, err := reopened.Activate(t.Context(), second, doc.Descriptor); err != nil || activated.Content != doc.Content {
		t.Fatalf("pack activation: %+v %v", activated, err)
	}
	report, err := reopened.Check(t.Context(), first, "pack", []Ref{ref})
	if err != nil || len(report.Roots) != 1 || report.Roots[0].Scope != "pack" || !report.Roots[0].Accessible ||
		report.Roots[0].Default || len(report.Entries) != 2 || report.SelectionChecks[0].Status != "match" {
		t.Fatalf("pack check: %+v %v", report, err)
	}
	if packs, err := reopened.RemovePackRoot(t.Context(), pack); err != nil || len(packs) != 0 {
		t.Fatalf("remove pack: %v %v", packs, err)
	}
	if _, err := reopened.RemovePackRoot(t.Context(), pack); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed an absent pack: %v", err)
	}
	if listed, err := reopened.List(t.Context(), first, "pack"); err != nil || len(listed) != 0 {
		t.Fatalf("removed pack still listed: %+v %v", listed, err)
	}
}

func TestPackEntriesListAfterUserEntriesInIDOrder(t *testing.T) {
	data, user, extra := t.TempDir(), canonicalDirectory(t), canonicalDirectory(t)
	workspace, pack := canonicalDirectory(t), canonicalDirectory(t)
	for i := 0; i < 20; i++ {
		seed(t, []string{user, extra}[i%2], fmt.Sprintf("z%02d", i), "user")
		seed(t, pack, fmt.Sprintf("a%02d", i), "pack")
	}
	catalog, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, data), user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.Reload(t.Context(), ReloadRequest{Workspace: workspace, RequestID: "extra",
		ApprovedRoots: []Root{{Scope: "user", Path: extra}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.AddPackRoot(t.Context(), pack); err != nil {
		t.Fatal(err)
	}
	listed, err := catalog.List(t.Context(), workspace, "all")
	if err != nil || len(listed) != 40 {
		t.Fatalf("listing: %d %v", len(listed), err)
	}
	for i, descriptor := range listed {
		want := fmt.Sprintf("z%02d", i)
		if i >= 20 {
			want = fmt.Sprintf("a%02d", i-20)
		}
		if descriptor.ID != want || (descriptor.Scope == "pack") != (i >= 20) {
			t.Fatalf("entry %d is %s/%s, want %s", i, descriptor.Scope, descriptor.ID, want)
		}
	}
}

func TestPackRootsShareRootProblemsAmbiguityAndLimits(t *testing.T) {
	data, user, workspace := t.TempDir(), canonicalDirectory(t), canonicalDirectory(t)
	catalog, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, data), user)
	if err != nil {
		t.Fatal(err)
	}
	roots := []string{canonicalDirectory(t), canonicalDirectory(t), canonicalDirectory(t), canonicalDirectory(t)}
	seed(t, roots[0], "shared", "first")
	seed(t, roots[1], "shared", "second")
	for i := 0; i < 257; i++ {
		seed(t, roots[2], fmt.Sprint("s", i), "overflow")
	}
	for i, root := range roots {
		if _, err := catalog.AddPackRoot(t.Context(), root); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if _, err := catalog.Get(t.Context(), workspace, "pack", "shared"); !errors.Is(err, ErrConflict) {
				t.Fatalf("ambiguous pack ID selected: %v", err)
			}
		}
	}
	if _, err := catalog.AddPackRoot(t.Context(), canonicalDirectory(t)); !errors.Is(err, ErrConflict) {
		t.Fatalf("fifth pack root accepted: %v", err)
	}
	report, err := catalog.Check(t.Context(), workspace, "pack", nil)
	if err != nil || len(report.Roots) != 4 || report.Roots[2].Accessible || report.Roots[2].Problem == "" ||
		len(report.Entries) != 1 || report.Entries[0].Descriptor.Available || len(report.Entries[0].Sources) != 2 {
		t.Fatalf("pack root problems: %+v %v", report, err)
	}
	if _, err := catalog.Get(t.Context(), workspace, "pack", "shared"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an overflowing pack root did not refuse reads: %v", err)
	}
	db := catalog.store.(sqlConfig).db
	for _, corrupt := range []string{
		`{"version":1,"workspaces":{},"packs":["/a","/b","/c","/d","/e"]}`,
		`{"version":1,"workspaces":{},"packs":["/a","/a"]}`,
		`{"version":1,"workspaces":{},"packs":["relative"]}`,
	} {
		execCatalogSQL(t, db, `UPDATE skills_catalog SET body=? WHERE name='state'`, corrupt)
		if _, err := catalog.PackRoots(); !errors.Is(err, ErrConfiguration) {
			t.Fatalf("invalid pack state accepted: %s %v", corrupt, err)
		}
	}

}
