package desktop

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/images"
)

func TestDesktopShotRefusesBadReceipts(t *testing.T) {
	for _, tc := range []string{"size", "over-cap", "digest", "shape", "path", "parent", "link", "hardlink", "dir-link", "public-mode", "put-error"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			dir := t.TempDir()
			shots := filepath.Join(dir, "shots")
			must(t, os.Mkdir(shots, 0700))
			path := filepath.Join(shots, "window.png")
			data := fixturePNG(t)
			must(t, os.WriteFile(path, data, 0600))
			shot := Shot{Path: "shots/window.png", Size: int64(len(data)), Width: 1, Height: 1, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
			switch tc {
			case "size":
				shot.Size++
			case "over-cap":
				shot.Size = images.MaxBytes + 1
				must(t, os.Truncate(path, shot.Size))
			case "digest":
				shot.SHA256 = "wrong"
			case "shape":
				shot.Width++
			case "path":
				shot.Path = filepath.Join(t.TempDir(), "elsewhere.png")
				must(t, os.WriteFile(shot.Path, data, 0600))
			case "parent":
				shot.Path = "shots/../shots/window.png"
			case "link", "hardlink":
				target := filepath.Join(shots, "target.png")
				must(t, os.Rename(path, target))
				if tc == "link" {
					must(t, os.Symlink("target.png", path))
				} else {
					must(t, os.Link(target, path))
				}
			case "dir-link":
				target := filepath.Join(t.TempDir(), "external")
				must(t, os.Rename(shots, target))
				must(t, os.Symlink(target, shots))
			case "public-mode":
				must(t, os.Chmod(path, 0644))
			}
			called := false
			putErr := errors.New("image store unavailable")
			_, err := consumeShot(ctx, dir, shot, func(context.Context, string, []byte) (images.Ref, error) {
				called = true
				return images.Ref{}, putErr
			})
			if err == nil || called != (tc == "put-error") || errors.Is(err, putErr) != called {
				t.Fatalf("put called=%v, err=%v", called, err)
			}
			switch tc {
			case "digest", "size", "shape", "over-cap", "put-error":
				entries, err := os.ReadDir(shots)
				must(t, err)
				if len(entries) != 0 {
					t.Fatalf("claimed screenshot leaked: %v", entries)
				}
			case "dir-link", "link", "hardlink", "path":
				check := path
				if tc == "path" {
					check = shot.Path
				}
				if _, err := os.Stat(check); err != nil {
					t.Fatalf("unowned entry removed: %v", err)
				}
			}
		})
	}
}
