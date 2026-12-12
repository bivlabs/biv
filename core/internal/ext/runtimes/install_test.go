package runtimes

import (
	"archive/tar"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestResolvePinnedRunner(t *testing.T) {
	for _, tt := range []struct {
		command, name, format string
		prefix                []string
	}{
		{"npx", "bun", "zip", []string{"x"}},
		{"uvx", "uv", "tar.gz", []string{"tool", "run"}},
	} {
		t.Run(tt.command, func(t *testing.T) {
			ctx := bounded(t)
			archive := fixture(t, tt.format, entry{"dist/" + tt.name, tar.TypeReg})
			s := server(t, func(w http.ResponseWriter, _ *http.Request) { w.Write(archive) })
			m := fixtureManager(t, t.TempDir(), tt.name, tt.format, archive, s)
			args := []string{"pkg", "one argument", "--flag"}
			got, err := m.Resolve(ctx, tt.command, args)
			wantPath := filepath.Join(m.dataDir, "runtimes", tt.name, "test-version", tt.name)
			if err != nil || !got.Managed || got.Path != wantPath || !slices.Equal(got.Args, append(tt.prefix, args...)) {
				t.Fatalf("mapping: %+v, %v", got, err)
			}
			if got.Download == nil || *got.Download != (Download{tt.name, "test-version"}) {
				t.Fatalf("first install notice: %v", got.Download)
			}
			content, err := os.ReadFile(got.Path)
			if err != nil || string(content) != payload {
				t.Fatalf("installed bytes: %q, %v", content, err)
			}
			info, err := os.Stat(got.Path)
			if err != nil || info.Mode().Perm()&0100 == 0 {
				t.Fatalf("not executable: %v, %v", info, err)
			}
			s.Close()
			path, notice, err := m.Ensure(ctx, tt.name)
			if err != nil || path != wantPath || notice != nil {
				t.Fatalf("offline cache hit: %q, %v, %v", path, notice, err)
			}
		})
	}
}

func TestUnmanagedCommandIsNotResolved(t *testing.T) {
	m, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"a", "b c"}
	for _, command := range []string{"bun", "/absolute/npx", "./uvx", "other"} {
		got, err := m.Resolve(bounded(t), command, args)
		if err != nil || got.Managed || got.Download != nil || got.Path != command || !slices.Equal(got.Args, args) {
			t.Fatalf("%s: %+v, %v", command, got, err)
		}
	}
	if path, _, err := m.Ensure(bounded(t), "../bin"); err == nil || path != "" {
		t.Fatalf("unexpected runtime path: %q, %v", path, err)
	}
}

func TestExplicitRepairKeepsDamagedRunnerUntilVerified(t *testing.T) {
	data := fixture(t, "zip", entry{"dist/bun", tar.TypeReg})
	var corrupt atomic.Bool
	s := server(t, func(w http.ResponseWriter, _ *http.Request) {
		if corrupt.Load() {
			w.Write([]byte("broken archive"))
			return
		}
		w.Write(data)
	})
	m := fixtureManager(t, t.TempDir(), "bun", "zip", data, s)
	path, _, err := m.Ensure(t.Context(), "bun")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("still executable"), 0700); err != nil {
		t.Fatal(err)
	}
	corrupt.Store(true)
	if _, _, err := m.Repair(t.Context(), "bun"); err == nil {
		t.Fatal("accepted damaged member or unverified replacement")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "still executable" {
		t.Fatal(string(b), err)
	}
	corrupt.Store(false)
	got, notice, err := m.Repair(t.Context(), "bun")
	if err != nil || got != path || notice == nil {
		t.Fatal(got, notice, err)
	}
	b, err := os.ReadFile(got)
	if err != nil || string(b) != payload {
		t.Fatal(string(b), err)
	}
	s.Close()
	if got, downloaded, err := m.Repair(t.Context(), "bun"); err != nil || got != path || downloaded != nil {
		t.Fatal(got, downloaded, err)
	}
}

func TestDigestCheckedBeforeExtraction(t *testing.T) {
	s := server(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("not an archive")) })
	m := fixtureManager(t, t.TempDir(), "bun", "zip", fixture(t, "zip", entry{"dist/bun", tar.TypeReg}), s)
	path, notice, err := m.Ensure(bounded(t), "bun")
	if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") || notice != nil || path != "" {
		t.Fatalf("digest failure: %q, %v, %v", path, notice, err)
	}
	assertEmpty(t, m, "bun")
}

func TestInterruptedDownloadIsNotPublished(t *testing.T) {
	timeout := bounded(t)
	ctx, cancel := context.WithCancel(timeout)
	defer cancel()
	s := server(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("partial"))
		w.(http.Flusher).Flush()
		cancel()
		select {
		case <-r.Context().Done():
		case <-timeout.Done():
		}
	})
	m := fixtureManager(t, t.TempDir(), "bun", "zip", nil, s)
	path, notice, err := m.Ensure(ctx, "bun")
	if !errors.Is(err, context.Canceled) || path != "" || notice != nil {
		t.Fatalf("interrupted download: %q, %v, %v", path, notice, err)
	}
	assertEmpty(t, m, "bun")
}

func TestConcurrentInstallersPublishOnce(t *testing.T) {
	ctx := bounded(t)
	data := fixture(t, "zip", entry{"dist/bun", tar.TypeReg})
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	s := server(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case arrived <- struct{}{}:
		case <-r.Context().Done():
			return
		}
		select {
		case <-release:
			w.Write(data)
		case <-r.Context().Done():
		}
	})
	type result struct {
		path   string
		notice *Download
		err    error
	}
	results := make(chan result, 8)
	dir := t.TempDir()
	for range 2 {
		m := fixtureManager(t, dir, "bun", "zip", data, s)
		for range 4 {
			go func() {
				path, notice, err := m.Ensure(ctx, "bun")
				results <- result{path, notice, err}
			}()
		}
	}
	for range 2 {
		select {
		case <-arrived:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(release)
	notices := 0
	for range 8 {
		select {
		case r := <-results:
			if r.err != nil || r.path != filepath.Join(dir, "runtimes", "bun", "test-version", "bun") {
				t.Fatalf("concurrent install: %+v", r)
			}
			if r.notice != nil {
				notices++
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if notices != 1 {
		t.Fatalf("got %d first-download notices", notices)
	}
}

func TestUnsafeEntryAfterExecutableRefusesWholeArchive(t *testing.T) {
	for _, format := range []string{"zip", "tar.gz"} {
		entries := []entry{{"../outside", tar.TypeReg}, {"/outside", tar.TypeReg}, {"link", tar.TypeSymlink}}
		if format == "tar.gz" {
			entries = append(entries, entry{"hardlink", tar.TypeLink})
		}
		for _, bad := range entries {
			t.Run(format+"/"+filepath.Base(bad.name), func(t *testing.T) {
				data := fixture(t, format, entry{"dist/bun", tar.TypeReg}, bad)
				s := server(t, func(w http.ResponseWriter, _ *http.Request) { w.Write(data) })
				m := fixtureManager(t, t.TempDir(), "bun", format, data, s)
				if path, notice, err := m.Ensure(bounded(t), "bun"); err == nil || path != "" || notice != nil {
					t.Fatalf("accepted unsafe %q: %q, %v, %v", bad.name, path, notice, err)
				}
				assertEmpty(t, m, "bun")
			})
		}
	}
}
