package browser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/ext/runtimes"
)

func TestDiscoverLoopExecutable(t *testing.T) {
	m := New(t.TempDir())
	t.Cleanup(func() { m.Close() })
	home, apps := t.TempDir(), t.TempDir()
	makeFile := func(path string, mode os.FileMode) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("not a program"), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	download := &runtimes.Download{Name: "browser", Version: "fixture"}
	resolve := func(want string, note *runtimes.Download, wantErr error) {
		t.Helper()
		path, got, err := m.resolveLoop(t.Context(), func() (string, error) { return home, nil }, apps,
			func(_ context.Context, root string) (string, *runtimes.Download, error) {
				if root != m.root {
					t.Fatalf("wrong download root: %q", root)
				}
				return "download", download, nil
			})
		if path != want || got != note || !errors.Is(err, wantErr) {
			t.Fatalf("resolved (%q, %v, %v), want (%q, %v, %v)", path, got, err, want, note, wantErr)
		}
	}
	resolve("download", download, nil)
	for _, name := range []string{"Chromium", "Brave Browser", "Microsoft Edge", "Google Chrome"} {
		for _, root := range []string{filepath.Join(home, "Applications"), apps} {
			exe := filepath.Join(root, name+".app", "Contents", "MacOS", name)
			makeFile(exe, 0700)
			resolve(exe, nil, nil)
		}
	}
	systemChrome := filepath.Join(apps, "Google Chrome.app/Contents/MacOS/Google Chrome")
	userChrome := filepath.Join(home, "Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	if err := os.Chmod(systemChrome, 0600); err != nil {
		t.Fatal(err)
	}
	resolve(userChrome, nil, nil)
	if err := os.Remove(systemChrome); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(systemChrome, 0700); err != nil {
		t.Fatal(err)
	}
	resolve(userChrome, nil, nil)
	if _, err := m.Configuration(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("discovery changed non-loop configuration: %v", err)
	}
	override := makeFile(filepath.Join(home, "explicit"), 0700)
	if err := m.Configure(Config{Executable: override}); err != nil {
		t.Fatal(err)
	}
	resolve(override, nil, nil)
	if err := os.Remove(override); err != nil {
		t.Fatal(err)
	}
	resolve("", nil, ErrExecutable)
}

func TestLoopRequestUsesAnInstalledBrowserOnlyWhereAllowed(t *testing.T) {
	root, apps, home := filepath.Join(t.TempDir(), "browser"), t.TempDir(), t.TempDir()
	chrome := filepath.Join(apps, "Google Chrome.app", "Contents", "MacOS", "Google Chrome")
	if err := os.MkdirAll(filepath.Dir(chrome), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chrome, []byte("not a program"), 0700); err != nil {
		t.Fatal(err)
	}
	m := New(root)
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	m.home, m.apps = func() (string, error) { return home, nil }, apps
	var launched []string
	m.launch = func(_ context.Context, exe string, args []string) (driver, error) {
		launched = append(launched, exe)
		return &windowDriver{pipe: pipe{done: make(chan struct{}), events: make(chan packet, 8)}, args: args}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	page := OpenRequest{Workspace: "ws", RunID: "run", URL: "http://localhost:8080/", Dev: true, Loop: true}
	if _, err := m.Open(ctx, page); !errors.Is(err, ErrNotConfigured) || len(launched) != 0 {
		t.Fatalf("a machine that does not allow it used an installed browser: %v %q", err, launched)
	}
	m.Installed = true
	if exe, err := LoopCapability(ctx, m); err != nil || exe != chrome || len(launched) != 0 {
		t.Fatalf("projection: %q, %v, launches %v", exe, err, launched)
	}
	if info, err := m.Open(ctx, page); err != nil || !info.Settled || !slices.Equal(launched, []string{chrome}) {
		t.Fatalf("loop page: %+v, %v, launched %q", info, err, launched)
	}
	plain := page
	plain.Loop, plain.RunID = false, "plain"
	if _, err := m.Open(ctx, plain); !errors.Is(err, ErrNotConfigured) || len(launched) != 1 {
		t.Fatalf("an ordinary run used an installed browser: %v %q", err, launched)
	}
	if exe, err := m.executable(ctx, true); err != nil || exe != chrome {
		t.Fatalf("loop read: %q, %v", exe, err)
	}
	if _, err := m.executable(ctx, false); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("ordinary read: %v", err)
	}
	if _, err := m.Configuration(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("discovery was saved as configuration: %v", err)
	}
}

func TestExplicitBrowserRepairKeepsOrdinarySelection(t *testing.T) {
	m := New(t.TempDir())
	t.Cleanup(func() { m.Close() })
	exe := filepath.Join(t.TempDir(), "selected")
	if err := os.WriteFile(exe, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.Configure(Config{Executable: exe}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	install := func(context.Context, string) (string, *runtimes.Download, error) {
		return "verified", nil, nil
	}
	if got, _, err := m.repairExecutable(t.Context(), install); err != nil || got != "verified" {
		t.Fatal(got, err)
	}
	got, _, err := m.resolveLoop(t.Context(), nil, "", install)
	if got != "verified" || err != nil {
		t.Fatal(got, err)
	}
	if cfg, err := m.Configuration(); err != nil || cfg.Executable != exe {
		t.Fatal(cfg, err)
	}
	if _, err := os.Stat(exe); !os.IsNotExist(err) {
		t.Fatal("wrote to the external executable", err)
	}
}
