package skills

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

func TestThePackUnpacksIntoAFolderNamedByItsContent(t *testing.T) {
	dir := t.TempDir()
	path, err := Unpack(dir)
	if err != nil || path != filepath.Join(dir, Digest()) || !regexp.MustCompile("^[0-9a-f]{16}$").MatchString(Digest()) {
		t.Fatalf("%q %v", path, err)
	}
	entries, _ := os.ReadDir(".")
	var source []string
	for _, e := range entries {
		if e.IsDir() {
			source = append(source, e.Name())
		}
	}
	if !slices.Equal(Names(), source) || len(Names()) != 20 {
		t.Fatalf("names %v, folders %v", Names(), source)
	}
	for _, name := range Names() {
		want, _ := os.ReadFile(filepath.Join(name, "SKILL.md"))
		got, err := os.ReadFile(filepath.Join(path, name, "SKILL.md"))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	skill := filepath.Join(path, Names()[0], "SKILL.md")
	before, _ := os.Stat(skill)
	if again, err := Unpack(dir); err != nil || again != path {
		t.Fatalf("again: %q %v", again, err)
	}
	if after, _ := os.Stat(skill); !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("an unpacked pack was written again")
	}
	if err := os.WriteFile(skill, []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Unpack(dir); err != nil {
		t.Fatal(err)
	}
	want, _ := os.ReadFile(filepath.Join(Names()[0], "SKILL.md"))
	if got, _ := os.ReadFile(skill); !bytes.Equal(got, want) {
		t.Fatal("a changed copy was not replaced")
	}
	stray := filepath.Join(path, "stray")
	if err := os.Mkdir(stray, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Unpack(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stray); !os.IsNotExist(err) {
		t.Fatalf("a folder outside the pack was kept: %v", err)
	}
	if digest := Digest(); digest != Digest() {
		t.Fatal("the digest moved")
	}
}

func TestOnlyTellsAnOlderCopyOfThePack(t *testing.T) {
	dir := t.TempDir()
	older := filepath.Join(dir, "older")
	for _, name := range Names()[:2] {
		if err := os.MkdirAll(filepath.Join(older, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if only, err := Only(older); err != nil || !only {
		t.Fatalf("an older copy: %v %v", only, err)
	}
	if err := os.Mkdir(filepath.Join(older, "mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	if only, _ := Only(older); only {
		t.Fatal("a folder with another skill was taken for the pack")
	}
	file := filepath.Join(dir, "file")
	if err := os.MkdirAll(file, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(file, "notes.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if only, _ := Only(file); only {
		t.Fatal("a folder holding a file was taken for the pack")
	}
	empty := filepath.Join(dir, "empty")
	os.Mkdir(empty, 0o755)
	if _, err := Only(empty); err == nil {
		t.Fatal("an empty folder was taken for the pack")
	}
}
