package removal

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func removalWrite(t *testing.T, dir, run, text string) RunFile {
	t.Helper()
	path := filepath.Join(dir, "runs", run+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	size, digest, err := Digest(path)
	if err != nil {
		t.Fatal(err)
	}
	return RunFile{ID: run, RequestID: run, SHA256: digest, Bytes: size}
}

func TestOpenFinishesATornMove(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	at := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	record := Record{Version: 1, ID: "R1", State: Removed, Thread: "t1", Workspace: "/w", Until: at.Add(Keep), At: at,
		Runs: []RunFile{removalWrite(t, dir, "one", "first\n"), removalWrite(t, dir, "two", "second\n")}}
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Append(record); err != nil {
		t.Fatal(err)
	}
	torn := errors.New("crash")
	r.moved = func(i int) error {
		if i == 0 {
			return torn
		}
		return nil
	}
	if err := r.MoveOut(record); !errors.Is(err, torn) {
		t.Fatalf("move = %v", err)
	}
	if _, err := os.Stat(r.Journal(record.Runs[1])); err != nil {
		t.Fatalf("the second journal moved before the crash: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, run := range record.Runs {
		if _, err := os.Stat(r.Journal(run)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s still in runs/: %v", run.ID, err)
		}
	}
	if got := r.Runs(); len(got) != 2 || got["one"] || got["two"] {
		t.Fatalf("runs = %v", got)
	}
	record.State = Restored
	if err := r.Append(record); err != nil {
		t.Fatal(err)
	}
	if err := r.MoveBack(record); err != nil {
		t.Fatal(err)
	}
	for _, run := range record.Runs {
		if size, digest, err := Digest(r.Journal(run)); err != nil || size != run.Bytes || digest != run.SHA256 {
			t.Fatalf("%s came back as %d %s: %v", run.ID, size, digest, err)
		}
	}
	if r.Held(record) {
		t.Fatal("the emptied folder stayed")
	}
}

func TestMoveBackRefusesAChangedJournal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	at := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	record := Record{Version: 1, ID: "R1", State: Removed, Thread: "t1", Workspace: "/w", Until: at.Add(Keep), At: at,
		Runs: []RunFile{removalWrite(t, dir, "one", "first\n")}}
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.MoveOut(record); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.held(record, record.Runs[0]), []byte("other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.MoveBack(record); err == nil {
		t.Fatal("a changed journal came back")
	}
	if _, err := os.Stat(r.Journal(record.Runs[0])); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("runs/ holds it: %v", err)
	}
}
