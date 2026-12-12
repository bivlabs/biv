package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
)

func TestApprovedWorkspaceRootCannotBeRetargetedAfterRegistration(t *testing.T) {
	workspace, user, outside := canonicalDirectory(t), t.TempDir(), canonicalDirectory(t)
	location := filepath.Join(workspace, "custom-skills")
	seed(t, location, "example", "inside")
	seed(t, outside, "example", "outside")
	catalog, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()), user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.Reload(t.Context(), ReloadRequest{Workspace: workspace, RequestID: "approve",
		ApprovedRoots: []Root{{Scope: "workspace", Path: location}}}); err != nil {
		t.Fatal(err)
	}
	original, err := catalog.Get(t.Context(), workspace, "workspace", "example")
	if err != nil || original.Content != "inside" {
		t.Fatalf("approved workspace source: %+v %v", original, err)
	}
	if err := os.Rename(location, location+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, location); err != nil {
		t.Fatal(err)
	}
	report, err := catalog.Check(t.Context(), workspace, "workspace", []Ref{{Scope: original.Scope, ID: original.ID, SHA256: original.SHA256}})
	if err != nil || len(report.Roots) != 2 || report.Roots[1].Accessible || report.SelectionChecks[0].Status != "unavailable" {
		t.Fatalf("retargeted root diagnostic: %+v %v", report, err)
	}
	if _, err := catalog.Get(t.Context(), workspace, "workspace", "example"); !errors.Is(err, ErrConflict) {
		t.Fatalf("retargeted root was read: %v", err)
	}
}

func TestRootLimitAndAmbiguityRefuseSelectionWithoutFirstWinner(t *testing.T) {
	workspace, user := canonicalDirectory(t), canonicalDirectory(t)
	catalog, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()), user)
	if err != nil {
		t.Fatal(err)
	}
	roots := []Root{}
	for i := 0; i < 9; i++ {
		roots = append(roots, Root{Scope: "user", Path: canonicalDirectory(t)})
		seed(t, roots[i].Path, "same", fmt.Sprintf("body-%d", i))
	}
	change := ReloadRequest{Workspace: workspace, RequestID: "too-many", ApprovedRoots: roots}
	if _, err := catalog.Reload(t.Context(), change); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted ninth root: %v", err)
	}
	change.RequestID, change.ApprovedRoots = "eight", roots[:8]
	if _, err := catalog.Reload(t.Context(), change); err != nil {
		t.Fatal(err)
	}
	report, err := catalog.Check(t.Context(), workspace, "user", []Ref{{Scope: "user", ID: "same", SHA256: digest("body-0")}})
	if err != nil || len(report.Entries) != 1 || len(report.Entries[0].Sources) != 8 || report.SelectionChecks[0].Status != "unavailable" {
		t.Fatalf("collision did not retain every source: %+v %v", report, err)
	}
	if _, err := catalog.Resolve(t.Context(), workspace, []Ref{{Scope: "user", ID: "same", SHA256: digest("body-0")}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("ambiguous selection silently selected first root: %v", err)
	}
}

func TestCheckRetainsObservedHashButRefusesUnverifiableSelection(t *testing.T) {
	workspace, user, extra := canonicalDirectory(t), canonicalDirectory(t), canonicalDirectory(t)
	seed(t, user, "example", "default body")
	catalog, err := OpenSQL(t.Context(), storagecheck.ProfileDB(t, t.TempDir()), user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.Reload(t.Context(), ReloadRequest{Workspace: workspace, RequestID: "approve",
		ApprovedRoots: []Root{{Scope: "user", Path: extra}}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	selected := []Ref{{Scope: "user", ID: "example", SHA256: digest("default body")}}
	report, err := catalog.Check(t.Context(), workspace, "user", selected)
	if err != nil || len(report.SelectionChecks) != 1 || report.SelectionChecks[0].Status != "unavailable" ||
		report.SelectionChecks[0].ObservedSHA256 != digest("default body") {
		t.Fatalf("unreadable approved root became a matching selection: %+v %v", report, err)
	}
	if _, err := catalog.Resolve(t.Context(), workspace, selected); err == nil {
		t.Fatal("unreadable approved root was silently ignored")
	}
}
