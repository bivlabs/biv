package bivhome

import (
	"path/filepath"
	"testing"
)

func TestEveryFolderIsInDotBivUnderHomeWhateverXDGSays(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, name := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(name, t.TempDir())
	}
	folders := []struct {
		want string
		at   func() (string, error)
	}{
		{"", Root}, {"core", Core}, {"settings", Settings}, {"drafts", Drafts}, {"skills", Skills},
	}
	for _, f := range folders {
		got, err := f.at()
		if want := filepath.Join(home, ".biv", f.want); err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", f.want, got, err, want)
		}
	}
	t.Setenv("HOME", "")
	for _, f := range folders {
		if got, err := f.at(); err == nil {
			t.Errorf("%q: without a home folder got %q", f.want, got)
		}
	}
}
