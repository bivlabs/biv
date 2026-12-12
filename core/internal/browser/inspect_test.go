package browser

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestInspectBrowserNeverStartsExecutableOrCreatesAProfile(t *testing.T) {
	root := t.TempDir()
	manager := New(root)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	marker := filepath.Join(root, "unexpected-execution")
	executable := filepath.Join(root, "browser")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nprintf executed > '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := manager.Configure(Config{Executable: executable}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(root, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	state, err := manager.Inspect()
	if err != nil || !state.Configured || !state.Executable {
		t.Fatalf("public readiness = %+v, %v", state, err)
	}
	for _, path := range []string{marker, filepath.Join(root, "profiles")} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("inspection performed a side effect at %s: %v", path, err)
		}
	}
	after, err := os.ReadFile(filepath.Join(root, "config.json"))
	if err != nil || string(after) != string(before) {
		t.Fatalf("inspection changed configuration: %v", err)
	}
}

func TestInspectBrowserDistinguishesMissingConfigurationAndExecutable(t *testing.T) {
	manager := New(t.TempDir())
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	state, err := manager.Inspect()
	if !errors.Is(err, ErrNotConfigured) || state.Configured || state.Executable {
		t.Fatalf("absent configuration: %+v %v", state, err)
	}
	executable := filepath.Join(t.TempDir(), "browser")
	if err := os.WriteFile(executable, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := manager.Configure(Config{Executable: executable}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(executable); err != nil {
		t.Fatal(err)
	}
	state, err = manager.Inspect()
	if !errors.Is(err, ErrExecutable) || !state.Configured || state.Executable {
		t.Fatalf("missing configured executable: %+v %v", state, err)
	}
}

func TestBrowserConfigurationRejectsNonregularAndOversizedInput(t *testing.T) {
	for _, kind := range []string{"pipe", "symlink", "oversized", "malformed"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "config.json")
			switch kind {
			case "pipe":
				if err := syscall.Mkfifo(path, 0600); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Symlink(filepath.Join(root, "outside"), path); err != nil {
					t.Fatal(err)
				}
			case "oversized":
				if err := os.WriteFile(path, make([]byte, (16<<10)+1), 0600); err != nil {
					t.Fatal(err)
				}
			case "malformed":
				if err := os.WriteFile(path, []byte(`{"private-value":`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			manager := New(root)
			t.Cleanup(func() {
				if err := manager.Close(); err != nil {
					t.Error(err)
				}
			})
			if _, err := manager.Inspect(); !errors.Is(err, ErrConfiguration) {
				t.Fatalf("%s: %v", kind, err)
			}
		})
	}
}
