package release

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/release/fixture"
)

func TestLocalReleaseInstallIsVerifiedStagedAndReversible(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("the release is for Macs with Apple silicon")
	}
	t.Setenv("TMPDIR", t.TempDir())
	from, home, path := t.TempDir(), t.TempDir(), t.TempDir()
	fixture.Programs(t, from, "package main\nfunc main() { println(22) }\n", "package main\nfunc main() {}\n")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	dir := filepath.Join(t.TempDir(), "release")
	trusted := filepath.Join(home, "trusted-installer")
	inv, err := Assemble(t.Context(), Options{From: from, Dir: dir, Installer: trusted, Script: "../../install.sh", Team: team}, fakeInspector{})
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, "bin's $tools")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(dir, "inventory.json")
	published := mustRead(t, manifest)
	pin := digest(published)
	pinInventory := func(inv Inventory) {
		buf, err := json.Marshal(inv)
		if err != nil {
			t.Fatal(err)
		}
		writeFixture(t, manifest, buf)
		pin = digest(buf)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	stopAfter, defaultFolder := "", false
	cmd := func(exe string, args ...string) *exec.Cmd {
		c := exec.CommandContext(ctx, exe, args...)
		c.Env = []string{"HOME=" + home, "ZDOTDIR=" + home, "TMPDIR=" + os.Getenv("TMPDIR"), "SHELL=/bin/zsh", "PATH=" + path,
			"BIV_INVENTORY_SHA256=" + pin, "BIV_INSTALL_LANG=en"}
		if defaultFolder {
			c.Env = append(c.Env, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XDG_DATA_HOME="+filepath.Join(home, ".local", "share"),
				"XDG_CACHE_HOME="+filepath.Join(home, ".cache"))
		} else {
			c.Env = append(c.Env, "BIV_INSTALL_DIR="+bin, "BIV_INSTALL_NO_SETUP=1")
		}
		if stopAfter != "" {
			c.Env = append(c.Env, "BIV_INSTALL_TEST_STOP_AFTER="+stopAfter)
		}
		return c
	}
	script := "../../install.sh"
	install := func(ok bool, args ...string) {
		t.Helper()
		out, err := cmd("/bin/sh", append([]string{script}, args...)...).CombinedOutput()
		if (err == nil) != ok {
			t.Fatalf("install success=%t wanted %t: %v\n%s", err == nil, ok, err, out)
		}
	}
	profile := filepath.Join(home, ".zprofile")
	before := []byte("export USER_A=1\n# user B")
	writeFixture(t, profile, before)
	old := []byte("#!/bin/sh\nprintf '11\\n'\n")
	for _, name := range []string{"biv", "biv-core"} {
		if err := os.WriteFile(filepath.Join(bin, name), old, 0700); err != nil {
			t.Fatal(err)
		}
	}
	assertOld := func() {
		t.Helper()
		out, err := cmd(filepath.Join(bin, "biv")).CombinedOutput()
		if err != nil || string(out) != "11\n" || !bytes.Equal(mustRead(t, filepath.Join(bin, "biv-core")), old) ||
			!bytes.Equal(mustRead(t, profile), before) {
			t.Fatal("previous installation changed", err, string(out))
		}
		for _, name := range []string{"biv-computer", "biv-video"} {
			if _, err := os.Lstat(filepath.Join(bin, name)); !os.IsNotExist(err) {
				t.Fatal("a program was left from a refused install", name, err)
			}
		}
	}
	for _, e := range inv.Entries {
		p := filepath.Join(dir, e.Archive)
		b := mustRead(t, p)
		corrupt := bytes.Clone(b)
		corrupt[9] ^= 1
		writeFixture(t, p, corrupt)
		install(false, "--source", dir)
		assertOld()
		writeFixture(t, p, b)
	}
	writeFixture(t, manifest, append(bytes.Clone(published), '\n'))
	install(false, "--source", dir)
	assertOld()
	for name, change := range map[string]func(*Signature){
		"unsigned":         func(s *Signature) { s.Authorities = []string{} },
		"altered":          func(s *Signature) { s.Intact = false },
		"another_team":     func(s *Signature) { s.TeamID = "OTHERTEAM1" },
		"not_developer_id": func(s *Signature) { s.DeveloperID = false },
		"no_runtime":       func(s *Signature) { s.HardenedRuntime = false },
		"identifier":       func(s *Signature) { s.Identifier = "biv" },
	} {
		var bad Inventory
		if err := json.Unmarshal(published, &bad); err != nil {
			t.Fatal(err)
		}
		change(bad.Entries[2].Signature)
		pinInventory(bad)
		install(false, "--source", dir)
		assertOld()
		t.Log("refused:", name)
	}
	writeFixture(t, manifest, published)
	pin = digest(published)
	script = trusted
	substitute := append(bytes.Clone(published), '\n')
	pin = digest(substitute)
	writeFixture(t, manifest, substitute)
	install(false, "--source", dir)
	assertOld()
	writeFixture(t, manifest, published)
	stopAfter = "1"
	install(false, "--source", dir)
	assertOld()
	stopAfter = ""
	install(true, "--source", dir)
	out, err := cmd("/bin/zsh", "-lc", "command -v biv && biv").CombinedOutput()
	if err != nil || string(out) != filepath.Join(bin, "biv")+"\n22\n" {
		t.Fatalf("login: %v %q", err, out)
	}
	for _, e := range inv.Entries {
		if digest(mustRead(t, filepath.Join(bin, e.Program))) != e.MemberSHA256 {
			t.Fatalf("%s is not the published program", e.Program)
		}
	}
	once := mustRead(t, profile)
	stat, err := os.Stat(filepath.Join(bin, "biv"))
	if err != nil {
		t.Fatal(err)
	}
	install(true, "--source", dir)
	again, err := os.Stat(filepath.Join(bin, "biv"))
	if err != nil || !os.SameFile(stat, again) || !bytes.Equal(mustRead(t, profile), once) {
		t.Fatal("installer rewrote a current installation", err)
	}
	extra := []byte("\n# later user edit\n")
	writeFixture(t, profile, append(once, extra...))
	for range 2 {
		install(true, "--undo")
		if !bytes.Equal(mustRead(t, profile), append(bytes.Clone(before), extra...)) {
			t.Fatalf("undo: %q", mustRead(t, profile))
		}
	}
	dirBefore := mustRead(t, profile)
	bin = filepath.Join(home, "new-root", "bin")
	stopAfter = "1"
	install(false, "--source", dir)
	if _, err := os.Lstat(filepath.Dir(bin)); !os.IsNotExist(err) || !bytes.Equal(mustRead(t, profile), dirBefore) {
		t.Fatalf("first-install rollback: %v %q", err, mustRead(t, profile))
	}
	stopAfter, defaultFolder = "", true
	install(true, "--source", dir)
	bin = filepath.Join(home, ".biv", "bin")
	for _, e := range inv.Entries {
		if digest(mustRead(t, filepath.Join(bin, e.Program))) != e.MemberSHA256 {
			t.Fatalf("%s is not in %s", e.Program, bin)
		}
	}
	out, err = cmd("/bin/zsh", "-lc", "command -v biv").CombinedOutput()
	if err != nil || string(out) != filepath.Join(bin, "biv")+"\n" {
		t.Fatalf("login: %v %q", err, out)
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
