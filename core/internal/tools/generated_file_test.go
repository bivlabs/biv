package tools_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/tools"
)

func TestGeneratedFileNeverReplacesAnExistingOrConcurrentTarget(t *testing.T) {
	for _, kind := range []string{"file", "link", "directory", "concurrent"} {
		t.Run(kind, func(t *testing.T) {
			workspace := t.TempDir()
			target := filepath.Join(workspace, "image.png")
			original := []byte("original")
			switch kind {
			case "file":
				if err := os.WriteFile(target, original, 0600); err != nil {
					t.Fatal(err)
				}
			case "link":
				if err := os.WriteFile(filepath.Join(workspace, "original"), original, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("original", target); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Mkdir(target, 0700); err != nil {
					t.Fatal(err)
				}
			}
			executor := tools.Executor{Workspace: workspace, Policy: tools.Policy{Write: true}}
			if kind == "concurrent" {
				executor.FileStarted = func(_ *os.Root, _, _, _ string) (tools.FileWriteHooks, error) {
					return tools.FileWriteHooks{Check: func() error {
						return os.WriteFile(target, original, 0600)
					}}, nil
				}
			}
			published, err := executor.CreateFile(t.Context(), tools.GeneratedFile{CallID: "image", Path: "image.png", Data: []byte("new")})
			if published || !errors.Is(err, os.ErrExist) {
				t.Fatalf("existing output was replaced: %t %v", published, err)
			}
			info, err := os.Lstat(target)
			if err != nil {
				t.Fatal(err)
			}
			if kind == "directory" {
				if !info.IsDir() {
					t.Fatal("output directory was replaced")
				}
			} else {
				content, err := os.ReadFile(target)
				if err != nil || !bytes.Equal(content, original) || kind == "link" && info.Mode()&os.ModeSymlink == 0 {
					t.Fatalf("existing bytes or link changed: %q %v", content, err)
				}
			}
		})
	}
}

func TestGeneratedFileUsesOnlyAnExistingGrantedDirectory(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, "art"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "outside")); err != nil {
		t.Fatal(err)
	}
	executor := tools.Executor{Workspace: workspace, Policy: tools.Policy{Write: true, WriteScope: []string{"art"}}}
	directory, err := executor.GeneratedDirectory(t.Context())
	if err != nil || directory != "art/generated-images" {
		t.Fatalf("generated destination ignored the child scope: %s %v", directory, err)
	}
	data := []byte{0, 1, 2, 255}
	path := filepath.Join(directory, "new.png")
	published, err := executor.CreateFile(t.Context(), tools.GeneratedFile{CallID: "new", Path: path, Data: data})
	if err != nil || !published {
		t.Fatalf("scoped publication failed: %t %v", published, err)
	}
	actual, err := os.ReadFile(filepath.Join(workspace, path))
	if err != nil || !bytes.Equal(actual, data) {
		t.Fatalf("binary output changed: %v", err)
	}
	for _, path := range []string{"other/new.png", "../new.png", "outside/new.png", filepath.Join(outside, "new.png")} {
		if published, err := executor.CreateFile(t.Context(), tools.GeneratedFile{Path: path, Data: data}); err == nil || published {
			t.Fatalf("out-of-scope output was created: %s", path)
		}
	}
	executor.Policy.WriteScope = []string{"art/generated-images/new.png"}
	if _, err := executor.GeneratedDirectory(t.Context()); !errors.Is(err, tools.ErrPermission) {
		t.Fatalf("exact file permission became a directory grant: %v", err)
	}
	executor.Policy.WriteScope, executor.Policy.Write = nil, false
	if published, err := executor.CreateFile(t.Context(), tools.GeneratedFile{Path: "denied.png", Data: data}); !errors.Is(err, tools.ErrPermission) || published {
		t.Fatalf("read-only writer created an image: %t %v", published, err)
	}
	executor.Policy.Write = true
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if published, err := executor.CreateFile(cancelled, tools.GeneratedFile{Path: "cancelled.png", Data: data}); !errors.Is(err, context.Canceled) || published {
		t.Fatalf("cancelled writer created an image: %t %v", published, err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("write escaped the workspace: %v %v", entries, err)
	}
}
