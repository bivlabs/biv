package cli

import (
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/skills"
)

func TestBivHomeHoldsSettingsTheEngineDefaultAndThePack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, name := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(name, t.TempDir())
	}
	paths, err := defaultPaths()
	root := filepath.Join(home, ".biv")
	want := localPaths{config: filepath.Join(root, "settings"), registration: filepath.Join(root, "settings", "runtime.json"),
		socket: filepath.Join(root, "core", "core.sock"), bivCore: filepath.Join(root, "core")}
	if err != nil || paths != want {
		t.Fatalf("got %+v, %v; want %+v", paths, err, want)
	}
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	folder, err := packFolder()
	if err != nil || folder != filepath.Join(real, ".biv", "skills") {
		t.Fatalf("the pack folder is %q, %v", folder, err)
	}
	pack, err := skills.Unpack(folder)
	if err != nil || pack != filepath.Join(real, ".biv", "skills", skills.Digest()) {
		t.Fatalf("the pack is at %q, %v", pack, err)
	}
}
