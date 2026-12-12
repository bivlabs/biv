package goalfile

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCommittedLinesAndTornTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "g.jsonl")
	var lines []string
	visit := func(b []byte) error { lines = append(lines, string(b)); return nil }
	f, err := Open(path, 128, visit)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range []string{"{\"unknown\":1}\n", "{}\n"} {
		if err := Append(f, []byte(line), i == 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = f.WriteString("torn"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	f, err = Open(path, 128, visit)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if !slices.Equal(lines, []string{"{\"unknown\":1}\n", "{}\n"}) {
		t.Fatal(lines)
	}
	if err := Append(f, []byte("next\n"), false); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "{\"unknown\":1}\n{}\nnext\n" {
		t.Fatalf("reopened bytes = %q, %v", b, err)
	}
	info, err := f.Stat()
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("mode: %v %v", info, err)
	}
	sentinel := errors.New("reject")
	rejected, err := Open(path, 128, func([]byte) error { return sentinel })
	if rejected != nil || !errors.Is(err, sentinel) {
		t.Fatalf("rejected replay = %v, %v", rejected, err)
	}
	rejected, err = Open(path, 1, visit)
	if rejected != nil || !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("oversized replay = %v, %v", rejected, err)
	}
}
func TestOnlyFirstAppendNeedsParentDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "original")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := Open(filepath.Join(dir, "g.jsonl"), 128, func([]byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = os.Rename(dir, filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if err = Append(f, []byte("1\n"), true); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("first append did not report parent failure: %v", err)
	}
	if err = Append(f, []byte("2\n"), false); err != nil {
		t.Fatal(err)
	}
}
