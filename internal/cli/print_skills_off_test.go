package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bivlabs/biv/internal/skillsoff"
)

func TestPrintOptionsCarryThePackListAndSayAnUnreadableOne(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	path, err := skillsoff.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	var errs bytes.Buffer
	if o := printOptions(Streams{Err: &errs}); o != nil || errs.Len() != 0 {
		t.Fatalf("a missing list: %+v %q", o, errs.String())
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"off":["pack/b","pack/a"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if o := printOptions(Streams{Err: &errs}); o == nil || !slices.Equal(o.SkillsOff, []string{"pack/a", "pack/b"}) || errs.Len() != 0 {
		t.Fatalf("a list: %+v %q", o, errs.String())
	}
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if o := printOptions(Streams{Err: &errs}); o != nil || errs.Len() == 0 {
		t.Fatalf("an unreadable list: %+v %q", o, errs.String())
	}
}
