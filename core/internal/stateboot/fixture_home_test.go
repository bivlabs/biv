package stateboot_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/testdata/statefixture"
)

func TestStateFixtureSkillsRootComesFromTheTestsOwnHome(t *testing.T) {
	startRoot := filepath.Join(os.Getenv("HOME"), ".agents", "skills")
	if root := statefixture.Stores(t, t.TempDir()).Skills.UserRoot; root == startRoot {
		t.Fatalf("the fixture handed over the real home's skills folder %q", root)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if root, want := statefixture.Stores(t, t.TempDir()).Skills.UserRoot, filepath.Join(home, ".agents", "skills"); root != want {
		t.Fatalf("skills root %q, want %q", root, want)
	}
}
