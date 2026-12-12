package redactfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRewrite(t *testing.T) {
	for _, stage := range []string{"ok", "write", "sync file", "validate", "rename", "sync directory", "close old"} {
		t.Run(stage, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "journal")
			if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			fault := errors.New(stage)
			var published, finished, discarded bool
			var fresh *os.File
			w := writer{syncDir: func(dir string) error {
				if !published || finished || dir != filepath.Dir(path) {
					t.Fatal("publication order")
				}
				if stage == "sync directory" {
					return fault
				}
				return syncParent(dir)
			}}
			err := w.rewrite(path, func(f *os.File) error {
				if stage == "sync file" {
					return f.Close()
				}
				if stage == "write" {
					return fault
				}
				_, err := f.WriteString("new")
				return err
			}, func(f *os.File) (func() error, error) {
				fresh = f
				var b [3]byte
				if _, err := f.ReadAt(b[:], 0); err != nil || string(b[:]) != "new" {
					t.Fatal(b, err)
				}
				if stage == "validate" {
					return nil, errors.Join(fault, f.Close())
				}
				if stage == "rename" {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(path, 0700); err != nil {
						t.Fatal(err)
					}
				}
				return func() error { discarded = true; return f.Close() }, nil
			}, func() func() error {
				published = true
				b, err := os.ReadFile(path)
				if err != nil || string(b) != "new" {
					t.Fatal(string(b), err)
				}
				return func() error {
					finished = true
					if stage == "close old" {
						return fault
					}
					return nil
				}
			})
			if (err == nil) != (stage == "ok") {
				t.Fatalf("error: %v", err)
			}
			if stage != "ok" && stage != "rename" && stage != "sync file" && !errors.Is(err, fault) {
				t.Fatal(err)
			}
			visible := stage == "ok" || stage == "sync directory" || stage == "close old"
			if published != visible || finished != visible || discarded != (stage == "rename") {
				t.Fatal(published, finished, discarded)
			}
			if visible {
				if err := fresh.Close(); err != nil {
					t.Fatal(err)
				}
			} else if stage != "rename" {
				b, err := os.ReadFile(path)
				if err != nil || string(b) != "old" {
					t.Fatal(b, err)
				}
			}
			if _, err := os.Stat(path + ".erasing"); !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		})
	}
}

func TestMissingDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "journal")
	if err := Rewrite(path, nil, nil, nil); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Rewrite: %v", err)
	}
}
