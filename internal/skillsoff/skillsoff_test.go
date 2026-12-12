package skillsoff

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSkillSwitchesKeepThePackForEveryWorkspaceAndEachWorkspacesOwn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	path, err := Path()
	if err != nil || path != filepath.Join(home, ".biv", "settings", "skills.json") {
		t.Fatalf("the skills file is at %q (%v)", path, err)
	}
	readA, writeA := Switches("/work/a")
	readB, writeB := Switches("/work/b")
	if off, err := readA(); err != nil || len(off) != 0 {
		t.Fatalf("a missing file switched skills off: %v %v", off, err)
	}
	if err := writeA([]string{"workspace/zz", "pack/zeta", "workspace/review", "pack/office-make", "pack/office-make"}); err != nil {
		t.Fatal(err)
	}
	if off, err := readA(); err != nil || !slices.Equal(off, []string{"pack/office-make", "pack/zeta", "workspace/review", "workspace/zz"}) {
		t.Fatalf("workspace a reads %v %v", off, err)
	}
	if off, err := readB(); err != nil || !slices.Equal(off, []string{"pack/office-make", "pack/zeta"}) {
		t.Fatalf("workspace b took a's own skills: %v %v", off, err)
	}
	if err := writeB([]string{"workspace/lint"}); err != nil {
		t.Fatal(err)
	}
	if off, err := readA(); err != nil || !slices.Equal(off, []string{"workspace/review", "workspace/zz"}) {
		t.Fatalf("the pack switch from b did not reach a, or b's own did: %v %v", off, err)
	}
	if err := writeA(nil); err != nil {
		t.Fatal(err)
	}
	if off, err := readA(); err != nil || len(off) != 0 {
		t.Fatalf("clearing a workspace's list left %v %v", off, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the file is not the user's alone: %v %v", info, err)
	}
	if data, err := os.ReadFile(path); err != nil || !strings.Contains(string(data), `"version": 1`) || strings.Contains(string(data), "/work/a") {
		t.Fatalf("the file has no version or keeps a cleared workspace: %s %v", data, err)
	}
	if err := os.WriteFile(path, []byte(`{"version":2,"off":["pack/x"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readA(); err == nil {
		t.Fatal("a file of another version was read")
	}
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readA(); err == nil {
		t.Fatal("a broken file read as no switches")
	}
	if err := writeA(nil); err == nil {
		t.Fatal("a broken file was overwritten")
	}
	if data, _ := os.ReadFile(path); string(data) != "not json" {
		t.Fatalf("the broken file changed: %q", data)
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	readNone, writeNone := Switches("/work/a")
	if _, err := readNone(); err == nil {
		t.Fatal("without a config dir the reader switched nothing off and said nothing")
	}
	if err := writeNone(nil); err == nil {
		t.Fatal("without a config dir the writer kept nothing and said nothing")
	}
}

func skillsHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	path, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func putFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPackListsOnlyPackSkillsSortedAndAtMostSixtyFour(t *testing.T) {
	path := skillsHome(t)
	if off, err := Pack(); err != nil || len(off) != 0 {
		t.Fatalf("a missing file switched off %v %v", off, err)
	}
	if o, err := Options(); err != nil || o != nil {
		t.Fatalf("a missing file made options %v %v", o, err)
	}
	putFile(t, path, `{"version":1,"off":["pack/zeta","pack/alpha","pack/zeta","pack/","other/x"],"workspaces":{"/w":["workspace/review"]}}`)
	if off, err := Pack(); err != nil || !slices.Equal(off, []string{"pack/alpha", "pack/zeta"}) {
		t.Fatalf("pack list %v %v", off, err)
	}
	if o, err := Options(); err != nil || o == nil || !slices.Equal(o.SkillsOff, []string{"pack/alpha", "pack/zeta"}) {
		t.Fatalf("options %+v %v", o, err)
	}
	var many []string
	for i := range 80 {
		many = append(many, fmt.Sprintf("pack/s%03d", i))
	}
	data, _ := json.Marshal(skillsFile{Version: 1, Off: many})
	putFile(t, path, string(data))
	if off, err := Pack(); err != nil || !slices.Equal(off, many[:MaxSent]) {
		t.Fatalf("cut list has %d, %v", len(off), err)
	}
	putFile(t, path, "not json")
	if off, err := Pack(); err == nil || off != nil {
		t.Fatalf("an unreadable file gave %v %v", off, err)
	}
	if o, err := Options(); err == nil || o != nil {
		t.Fatalf("an unreadable file gave options %v %v", o, err)
	}
}
