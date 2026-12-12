package skills

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seed(t *testing.T, directory, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(directory, name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, name, "SKILL.md"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogKeepsScopesAndExactSelectedContent(t *testing.T) {
	workspace, user := t.TempDir(), t.TempDir()
	local := filepath.Join(workspace, ".agents", "skills")
	body := "---\nname: 'example'\ndescription: >-\n  first\n  second\n---\n한글 \"quoted\" body\n"
	seed(t, local, "same", body)
	seed(t, user, "same", "different user skill")
	catalog := Catalog{UserRoot: user, everyFolder: true}
	entries, err := catalog.List(t.Context(), workspace, "all")
	if err != nil || len(entries) != 2 || entries[0].Scope != "workspace" || entries[1].Scope != "user" {
		t.Fatalf("scopes: %+v %v", entries, err)
	}
	if entries[0].Name != "example" || entries[0].Description != "first second" {
		t.Fatalf("metadata: %+v", entries[0])
	}
	refs := []Ref{{Scope: "workspace", ID: "same", SHA256: entries[0].SHA256},
		{Scope: "user", ID: "same", SHA256: entries[1].SHA256}}
	documents, err := catalog.Resolve(t.Context(), workspace, refs)
	if err != nil || len(documents) != 2 || documents[0].Content != body || documents[1].Content != "different user skill" {
		t.Fatalf("selected content: %+v %v", documents, err)
	}
	seed(t, local, "same", "new content")
	if _, err := catalog.Resolve(t.Context(), workspace, refs); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed selection: %v", err)
	}
}

func TestReferenceStaysInsideSelectedSkill(t *testing.T) {
	workspace, user := t.TempDir(), t.TempDir()
	seed(t, user, "chosen", "chosen")
	seed(t, user, "other", "other")
	if err := os.Symlink("../other/SKILL.md", filepath.Join(user, "chosen", "escape.md")); err != nil {
		t.Fatal(err)
	}
	catalog := Catalog{UserRoot: user}
	selected := Ref{Scope: "user", ID: "chosen", SHA256: digest("chosen")}
	for _, path := range []string{"escape.md", "../other/SKILL.md", "/etc/hosts", ".", "a/../SKILL.md"} {
		t.Run(path, func(t *testing.T) {
			if _, err := catalog.ReadReference(t.Context(), workspace, selected, path); err == nil {
				t.Fatal("reference escaped the selected skill")
			}
		})
	}
	value, err := catalog.ReadReference(t.Context(), workspace, selected, "SKILL.md")
	if err != nil || value.Content != "chosen" || value.SHA256 != selected.SHA256 {
		t.Fatalf("reference: %+v %v", value, err)
	}
}

func TestSkillRootsRejectEscapingSymlinks(t *testing.T) {
	workspace, user, outside := t.TempDir(), t.TempDir(), t.TempDir()
	seed(t, outside, "external", "outside")
	if err := os.Symlink(filepath.Join(outside, "external"), filepath.Join(user, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, ".agents")); err != nil {
		t.Fatal(err)
	}
	catalog := Catalog{UserRoot: user, everyFolder: true}
	if _, err := catalog.Get(t.Context(), workspace, "user", "escape"); err == nil {
		t.Fatal("catalog followed a skill outside its root")
	}
	if _, err := catalog.List(t.Context(), workspace, "workspace"); err == nil {
		t.Fatal("workspace catalog escaped via .agents")
	}
}

func TestCatalogReportsUnreadableDocumentsWithoutTruncating(t *testing.T) {
	workspace, user := t.TempDir(), t.TempDir()
	seed(t, user, "large", strings.Repeat("x", MaxBytes+1))
	seed(t, user, "binary", string([]byte{0xff, 0xfe}))
	seed(t, user, "valid", "ok")
	catalog := Catalog{UserRoot: user}
	entries, err := catalog.List(t.Context(), workspace, "user")
	if err != nil || len(entries) != 3 {
		t.Fatalf("catalog: %+v %v", entries, err)
	}
	for _, item := range entries {
		if item.Available != (item.ID == "valid") {
			t.Fatalf("availability: %+v", item)
		}
	}
}
