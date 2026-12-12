package trust

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefinitionFingerprint(t *testing.T) {
	const normalized = `{"a":{"one":1,"two":2},"b":[9007199254740993,2]}`
	f, err := DefinitionFingerprint([]byte(` { "b": [9007199254740993,2], "a":{"two":2,"one":1} } `))
	if err != nil || string(f) != fmt.Sprintf("%x", sha256.Sum256([]byte(normalized))) {
		t.Fatalf("normalized digest: %q, %v", f, err)
	}
	for _, bad := range []string{`{} {}`, `{"x":[{"a":1,"\u0061":2}]}`, `[`} {
		if f, err := DefinitionFingerprint([]byte(bad)); f != "" || err == nil {
			t.Errorf("accepted %q: %s, %v", bad, f, err)
		}
	}
}

func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestPluginTracksWholeTree(t *testing.T) {
	makeTree := func(order []string) string {
		dir := t.TempDir()
		mustOK(t, os.Mkdir(filepath.Join(dir, "scripts"), 0700))
		for _, name := range order {
			mustOK(t, os.WriteFile(filepath.Join(dir, name), []byte(name), 0600))
		}
		mustOK(t, os.Symlink("scripts/check", filepath.Join(dir, "check")))
		mustOK(t, os.Symlink("scripts", filepath.Join(dir, "tools")))
		return dir
	}
	digest := func(dir string) Fingerprint {
		t.Helper()
		f, err := PluginFingerprint(dir)
		mustOK(t, err)
		return f
	}
	a := makeTree([]string{"manifest", ".hidden", "scripts/check"})
	b := makeTree([]string{"scripts/check", ".hidden", "manifest"})
	base := digest(a)
	if base != digest(b) {
		t.Fatal("location or insertion order changed plugin digest")
	}
	for _, change := range []func() error{
		func() error { return os.Chmod(filepath.Join(a, "scripts/check"), 0700) },
		func() error { return os.WriteFile(filepath.Join(a, ".hidden"), []byte("changed"), 0600) },
		func() error { return os.Rename(filepath.Join(a, "manifest"), filepath.Join(a, "metadata")) },
		func() error { return os.WriteFile(filepath.Join(a, "extra"), nil, 0600) },
	} {
		mustOK(t, change())
		newDigest := digest(a)
		if base == newDigest {
			t.Fatal("changed plugin kept its digest")
		}
		base = newDigest
	}
}

func TestProjectTracksDefinitionsAndReferencedFilesOnly(t *testing.T) {
	dir := t.TempDir()
	check := filepath.Join(dir, "check")
	mustOK(t, os.WriteFile(check, []byte("first"), 0600))
	mustOK(t, os.Symlink("check", filepath.Join(dir, "alias")))
	digest := func(def string, paths ...string) Fingerprint {
		t.Helper()
		f, err := ProjectFingerprint(dir, []byte(def), paths)
		mustOK(t, err)
		return f
	}
	base := digest(`{}`, "alias", check)
	mustOK(t, os.WriteFile(filepath.Join(dir, "notes"), nil, 0600))
	if base != digest(` { } `, "./check", "alias", "check") {
		t.Fatal("reference ordering, duplication or unrelated file affected the project")
	}
	if base == digest(`{"hook":1}`, "alias", check) {
		t.Fatal("changed definition retained project trust")
	}
	aliased := digest(`{}`, "alias")
	mustOK(t, os.WriteFile(check, []byte("other"), 0600))
	if aliased == digest(`{}`, "alias") {
		t.Fatal("changed script reached through symlink retained project trust")
	}
}

func TestFingerprintRefusesOutsideFiles(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "project")
	mustOK(t, os.Mkdir(dir, 0700))
	outside := filepath.Join(parent, "external")
	mustOK(t, os.WriteFile(outside, []byte("outside"), 0600))
	mustOK(t, os.Symlink("../external", filepath.Join(dir, "link")))
	mustOK(t, os.Symlink("..", filepath.Join(dir, "linked-dir")))
	for _, path := range []string{outside, "../external", "link", "linked-dir/external", "missing"} {
		f, err := ProjectFingerprint(dir, []byte("{}"), []string{path})
		if f != "" || err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("reference %q: %q, %v", path, f, err)
		}
	}
	if f, err := PluginFingerprint(dir); f != "" || err == nil {
		t.Errorf("plugin with escaping symlink: %q, %v", f, err)
	}
}
