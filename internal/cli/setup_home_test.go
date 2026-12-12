package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func newSetupHome(t *testing.T) setupHome {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "biv-setup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	link := dir + "-home"
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(link) })
	t.Setenv("HOME", link)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(link, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(link, "share"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(link, "cache"))
	t.Setenv("BIV_INSTALL_LANG", "en")
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := setupHome{dir: dir, data: filepath.Join(dir, "data"), config: filepath.Join(link, ".biv", "settings"), bivCore: filepath.Join(dir, "biv-core"), real: real}
	if err := os.MkdirAll(h.data, 0o700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nBIV_TEST_CORE=1 BIV_TEST_CORE_EXE='%s' exec '%s' \"$@\"\n", h.bivCore, exe)
	if err := os.WriteFile(h.bivCore, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/usr/bin/true", filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return h
}
