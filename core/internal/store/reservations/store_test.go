package reservations

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func sample(id, key string) Record {
	return Record{Thread: id, Workspace: "/work", CreatedAt: time.Date(2026, 11, 2, 0, 0, 0, 42, time.UTC),
		Key: strings.Repeat(key, 64), Digest: strings.Repeat("c", 64)}
}

func TestAppendReplayAndTornTail(t *testing.T) {
	dir := t.TempDir()
	s, records, err := Open(dir)
	if err != nil || len(records) != 0 {
		t.Fatalf("open empty: %v, %v", records, err)
	}
	first, fork := sample("root", "a"), sample("branch", "b")
	fork.Parent, fork.ForkRun, fork.ForkSeq, fork.ForkFrom = first.Thread, "run", 12, "/old/work"
	if err := s.Append(first); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "threads", "reservations.jsonl")
	for path, mode := range map[string]os.FileMode{filepath.Dir(path): 0700, path: 0600} {
		if info, err := os.Lstat(path); err != nil || info.Mode().Perm() != mode {
			t.Fatalf("mode of %s: %v (%v)", path, info, err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(slices.Clone(raw), `{"v":1`...), 0600); err != nil {
		t.Fatal(err)
	}
	s, records, err = Open(dir)
	if err != nil || !slices.Equal(records, []Record{first}) {
		t.Fatalf("replay torn tail: %v, %v", records, err)
	}
	if repaired, err := os.ReadFile(path); err != nil || !bytes.Equal(repaired, raw) {
		t.Fatalf("repair changed committed prefix: %q (%v)", repaired, err)
	}
	for _, duplicate := range []Record{sample("root", "b"), sample("branch", "a")} {
		if err := s.Append(duplicate); err == nil {
			t.Fatal("accepted duplicate reservation")
		}
	}
	if err := s.Append(fork); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, records, err = Open(dir)
	if err != nil || !slices.Equal(records, []Record{first, fork}) {
		t.Fatalf("replay after repair: %v, %v", records, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestReservationRegistrationReplay(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	folder := filepath.Join(dir, "threads")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	old := `{"v":1,"seq":1,"kind":"reserved","thread":"prior","workspace":"/work","created_at":"2026-11-02T00:00:00Z","key":"` + strings.Repeat("a", 64) + `","digest":"` + strings.Repeat("c", 64) + `"}`
	if err := os.WriteFile(filepath.Join(folder, "reservations.jsonl"), []byte(old+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, records, err := Open(dir)
	if err != nil || len(records) != 1 || records[0].Client != "" || records[0].Thread != "prior" {
		t.Fatalf("legacy replay: %+v %v", records, err)
	}
	next := sample("new", "b")
	next.Client = "task-registration"
	if err := s.Append(next); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, records, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if len(records) != 2 || records[1] != next {
		t.Fatalf("registration replay: %+v", records)
	}
}

func TestRejectCompleteCorruption(t *testing.T) {
	const prefix = `{"v":1,"seq":1,"kind":"reserved","thread":"t1","workspace":"/work","created_at":"2026-11-02T00:00:00Z","key":"`
	first := prefix + strings.Repeat("a", 64) + `","digest":"` + strings.Repeat("d", 64) + `"}`
	second := strings.NewReplacer(`"seq":1`, `"seq":2`, `"t1"`, `"t2"`, strings.Repeat("a", 64), strings.Repeat("b", 64)).Replace(first)
	for name, line := range map[string]string{
		"malformed": `{"v":1`,
		"version":   strings.Replace(second, `"v":1`, `"v":2`, 1),
		"kind":      strings.Replace(second, "reserved", "consumed", 1),
		"sequence":  strings.Replace(second, `"seq":2`, `"seq":1`, 1),
		"thread":    strings.Replace(second, `"t2"`, `"t1"`, 1),
		"key":       strings.Replace(second, strings.Repeat("b", 64), strings.Repeat("a", 64), 1),
		"fork":      strings.Replace(second, `"t2"`, `"t2","parent":"t1"`, 1),
		"moved":     strings.Replace(second, `"t2"`, `"t2","fork_from":"/old/work"`, 1),
		"relative":  strings.Replace(second, `"t2"`, `"t2","parent":"t1","fork_run":"run","fork_seq":3,"fork_from":"old/work"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			d := filepath.Join(dir, "threads")
			if err := os.Mkdir(d, 0700); err != nil {
				t.Fatal(err)
			}
			raw := first + "\n" + line + "\n"
			path := filepath.Join(d, "reservations.jsonl")
			if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			if s, _, err := Open(dir); err == nil {
				s.Close()
				t.Fatal("opened corrupt log")
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != raw {
				t.Fatalf("modified corrupt log: %q (%v)", got, err)
			}
		})
	}
}

func TestRejectUnsafeLog(t *testing.T) {
	for _, kind := range []string{"symlink", "directory", "public-file", "public-directory"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			d := filepath.Join(dir, "threads")
			if err := os.Mkdir(d, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(d, "reservations.jsonl")
			var err error
			switch kind {
			case "symlink":
				dest := filepath.Join(d, "other")
				if err := os.WriteFile(dest, nil, 0600); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink(dest, path)
			case "directory":
				err = os.Mkdir(path, 0700)
			case "public-file":
				if err := os.WriteFile(path, nil, 0600); err != nil {
					t.Fatal(err)
				}
				err = os.Chmod(path, 0644)
			case "public-directory":
				err = os.Chmod(d, 0755)
			}
			if err != nil {
				t.Fatal(err)
			}
			if s, _, err := Open(dir); err == nil {
				s.Close()
				t.Fatal("opened unsafe reservation log")
			}
		})
	}
}
