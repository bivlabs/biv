package evidence

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCaptureRefusesLinksUnsupportedNodesAndOversizedScopes(t *testing.T) {
	for _, scenario := range []string{"outside-link", "inside-link", "ancestor-link", "dangling-link", "fifo", "file-size", "total-size", "entries", "directory-listing"} {
		t.Run(scenario, func(t *testing.T) {
			workspace := t.TempDir()
			scope := Scope{Paths: []string{"."}}
			switch scenario {
			case "outside-link", "inside-link", "ancestor-link", "dangling-link":
				target := t.TempDir()
				put(t, target, "secret", []byte("outside"))
				if scenario == "inside-link" {
					put(t, workspace, "real", []byte("inside"))
					target = "real"
				}
				if scenario == "dangling-link" {
					target = "absent"
				}
				if err := os.Symlink(target, filepath.Join(workspace, "link")); err != nil {
					t.Fatal(err)
				}
				if scenario == "ancestor-link" {
					scope.Paths = []string{"link/secret"}
				}
			case "fifo":
				if err := syscall.Mkfifo(filepath.Join(workspace, "fifo"), 0600); err != nil {
					t.Fatal(err)
				}
			case "file-size":
				put(t, workspace, "big", bytes.Repeat([]byte{'x'}, MaxFileBytes+1))
			case "total-size":
				for i := range 5 {
					put(t, workspace, fmt.Sprintf("f%d", i), bytes.Repeat([]byte{'x'}, MaxFileBytes))
				}
			case "entries", "directory-listing":
				count := MaxEntries
				if scenario == "directory-listing" {
					count++
				}
				for i := range count {
					put(t, workspace, fmt.Sprintf("f%03d", i), nil)
				}
			}
			obs, err := Capture(t.Context(), workspace, scope, true)
			if err != nil || obs.Complete || obs.SHA256 != "" || len(obs.Problems) == 0 || len(obs.Entries) > MaxEntries {
				t.Fatalf("incomplete evidence claimed full identity: %+v %v", obs, err)
			}
			var size int
			for _, entry := range obs.Entries {
				size += len(entry.Content)
				if entry.Path == "link" || entry.Path == "link/secret" || entry.Path == "fifo" {
					t.Fatalf("read unsupported node: %+v", entry)
				}
			}
			if size > MaxTotalBytes {
				t.Fatalf("retained %d bytes", size)
			}
		})
	}
}

func TestScanDetectsChangesWithoutTimingRaces(t *testing.T) {
	for _, scenario := range []string{"replacement", "directory-entry", "missing-created", "leaf-link", "ancestor-link", "io-error"} {
		t.Run(scenario, func(t *testing.T) {
			workspace := t.TempDir()
			put(t, workspace, "dir/file", []byte("initial"))
			root, err := os.OpenRoot(workspace)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			s := newScan(t.Context(), root, Scope{Paths: []string{"."}}, true)
			info, err := s.inspect("dir/file")
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "replacement":
				put(t, workspace, "replacement", []byte("initial"))
				if err := os.Rename(filepath.Join(workspace, "replacement"), filepath.Join(workspace, "dir/file")); err != nil {
					t.Fatal(err)
				}
				_, err = s.readFile("dir/file", info)
			case "directory-entry":
				put(t, workspace, "dir/new", nil)
				changed := s.nodes["dir"].ModTime().Add(time.Second)
				if err := os.Chtimes(filepath.Join(workspace, "dir"), changed, changed); err != nil {
					t.Fatal(err)
				}
				_, err = s.inspect("dir")
			case "missing-created":
				if _, missingErr := s.inspect("absent"); !errors.Is(missingErr, os.ErrNotExist) {
					t.Fatal(missingErr)
				}
				put(t, workspace, "absent", nil)
				_, err = s.inspect("absent")
			case "leaf-link":
				if err := os.Rename(filepath.Join(workspace, "dir/file"), filepath.Join(workspace, "dir/real")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("real", filepath.Join(workspace, "dir/file")); err != nil {
					t.Fatal(err)
				}
				_, err = s.readFile("dir/file", info)
			case "ancestor-link":
				if err := os.Rename(filepath.Join(workspace, "dir"), filepath.Join(workspace, "moved")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("moved", filepath.Join(workspace, "dir")); err != nil {
					t.Fatal(err)
				}
				_, err = s.readFile("dir/file", info)
			case "io-error":
				if err := root.Close(); err != nil {
					t.Fatal(err)
				}
				s.run()
				if len(s.problems) == 0 {
					t.Fatal("I/O failure was lost")
				}
				return
			}
			if err == nil {
				t.Fatal("observable change was accepted")
			}
		})
	}
}

func TestCaptureLongFilesystemPathsAreIncomplete(t *testing.T) {
	workspace := t.TempDir()
	root, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	current := root
	for range 6 {
		name := strings.Repeat("x", 200)
		if err := current.Mkdir(name, 0700); err != nil {
			t.Fatal(err)
		}
		next, err := current.OpenRoot(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := current.Close(); err != nil {
			t.Fatal(err)
		}
		current = next
	}
	if err := current.Close(); err != nil {
		t.Fatal(err)
	}
	obs, err := Capture(t.Context(), workspace, Scope{Paths: []string{"."}}, false)
	if err != nil || obs.Complete || obs.SHA256 != "" || len(obs.Problems) == 0 {
		t.Fatalf("long entry accepted: %+v %v", obs, err)
	}
	for _, entry := range obs.Entries {
		if len(entry.Path) > MaxPathBytes {
			t.Fatalf("unbounded entry: %d", len(entry.Path))
		}
	}
}

func TestDisjointWriteDuringFileObservation(t *testing.T) {
	for _, dir := range []string{".", "nested"} {
		t.Run(filepath.Base(dir)+"-parent", func(t *testing.T) {
			ws := t.TempDir()
			target := filepath.Join(dir, "right")
			put(t, ws, target, []byte("right"))
			root, err := os.OpenRoot(ws)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			scope := Scope{Paths: []string{target}, GraphPlan: &GraphPlan{RequiredInputs: []string{target}}}
			first := newScan(t.Context(), root, scope, false)
			first.planned = &inventoryScan{workspace: ws}
			if _, err := first.inspect(target); err != nil {
				t.Fatal(err)
			}
			tree := newScan(t.Context(), root, Scope{Paths: []string{dir}, GraphPlan: scope.GraphPlan}, false)
			if _, err := tree.inspect(dir); err != nil {
				t.Fatal(err)
			}
			writeSibling := func(name string) {
				t.Helper()
				put(t, ws, filepath.Join(dir, name), []byte(name))
				stamp := first.nodes[dir].ModTime().Add(time.Second)
				if err := os.Chtimes(filepath.Join(ws, dir), stamp, stamp); err != nil {
					t.Fatal(err)
				}
			}
			writeSibling("left")
			if _, err := tree.inspect(dir); !errors.Is(err, ErrUnstable) {
				t.Fatalf("changed directory listing accepted: %v", err)
			}
			first.run(target)
			if len(first.problems) != 0 || len(first.entries) != 1 || first.entries[0].SHA256 != digest([]byte("right")) {
				t.Fatalf("first pass: entries=%+v problems=%v", first.entries, first.problems)
			}
			writeSibling("another")
			verify := newScan(t.Context(), root, scope, false)
			verify.planned = &inventoryScan{workspace: ws}
			verify.run()
			if len(verify.problems) != 0 || !sameScans(first, verify) {
				t.Fatalf("verification lost the unchanged target: entries=%+v problems=%v", verify.entries, verify.problems)
			}
			put(t, ws, "replacement", []byte("right"))
			if err := root.Rename("replacement", target); err != nil {
				t.Fatal(err)
			}
			if _, err := verify.inspect(target); !errors.Is(err, ErrUnstable) {
				t.Fatalf("replaced target accepted: %v", err)
			}
		})
	}
}

func TestReadChecksCancellationBeforeContentRead(t *testing.T) {
	workspace := t.TempDir()
	put(t, workspace, "file", []byte("content"))
	file, err := os.Open(filepath.Join(workspace, "file"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	ctx, cancel := context.WithCancel(t.Context())
	reader := contextReader{ctx: ctx, file: file}
	cancel()
	buffer := make([]byte, 7)
	n, err := reader.Read(buffer)
	if n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("read after cancellation: %d %v", n, err)
	}
}

func TestArtifactStreamBudgetIsCumulativeAndIndependent(t *testing.T) {
	ws := t.TempDir()
	put(t, ws, "source", []byte("source"))
	put(t, ws, "cache/a", []byte("prev"))
	put(t, ws, "cache/b", nil)
	if err := os.Truncate(filepath.Join(ws, "cache/b"), 4<<30); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(ws)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s := newScan(t.Context(), root, Scope{GraphPlan: &GraphPlan{ArtifactPaths: []string{"cache"}}}, false)
	s.planned = &inventoryScan{workspace: ws}
	for _, name := range []string{"source", "cache/a", "cache/b"} {
		info, err := s.inspect(name)
		if err != nil {
			t.Fatal(err)
		}
		err = s.hashEntry(&Entry{Path: name}, info)
		if name == "cache/b" {
			if !errors.Is(err, ErrLimit) || !strings.Contains(err.Error(), "cumulative artifact streaming budget: used 4 bytes, next 4294967296 bytes, limit 4294967296 bytes") {
				t.Fatalf("wrong artifact budget rejection: %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
}
