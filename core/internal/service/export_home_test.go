package service

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExportShortenHomeLeavesNeighbours(t *testing.T) {
	for _, tc := range []struct {
		home, text, want string
		n                int
	}{
		{"/Users/a", "/Users/a/shop `/Users/a` /Users/ab /Users/a.old /Users/a", "~/shop `~` /Users/ab /Users/a.old ~", 3},
		{"/Users/a/", "cd /Users/a/x", "cd ~/x", 1},
		{"", "/Users/a/x", "/Users/a/x", 0},
		{"/", "/Users/a/x", "/Users/a/x", 0},
		{"relative", "relative/x", "relative/x", 0},
	} {
		if got, n := exportShortenHome(tc.text, tc.home); got != tc.want || n != tc.n {
			t.Errorf("home %q: got %q (%d), want %q (%d)", tc.home, got, n, tc.want, tc.n)
		}
	}
}

func TestExportHomeEverySpelling(t *testing.T) {
	real := filepath.Join(t.TempDir(), "real")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(real, home); err != nil {
		t.Fatal(err)
	}
	text := home + "/a " + resolved + "/b /System/Volumes/Data" + home + "/c /System/Volumes/Data" + resolved + " " + home + "x"
	got, n := exportShortenHome(text, home)
	if want := "~/a ~/b ~/c ~ " + home + "x"; got != want || n != 4 {
		t.Fatalf("got %q (%d), want %q", got, n, want)
	}
}
