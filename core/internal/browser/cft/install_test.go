package cft

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func TestInstalledInspectsOnlyPublishedSetup(t *testing.T) {
	p, ok := pins[runtime.GOARCH]
	if !ok || runtime.GOOS != "darwin" {
		t.Skip("no managed browser on this platform")
	}
	root := filepath.Join(t.TempDir(), "browser")
	if _, _, err := Installed(t.Context(), root); err == nil {
		t.Fatal("accepted absent installation")
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("lookup created browser data", err)
	}
	dest, _, path := p.paths(root)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Installed(t.Context(), root); err == nil {
		t.Fatal("accepted unpublished release")
	}
	if err := os.WriteFile(filepath.Join(dest, ".complete"), []byte(p.digest), 0600); err != nil {
		t.Fatal(err)
	}
	got, download, err := Installed(t.Context(), root)
	if err != nil || got != path || download != nil {
		t.Fatalf("read-only lookup: %s, %v, %v", got, download, err)
	}
}

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fixture(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, e := range []struct {
		path string
		mode os.FileMode
		data string
	}{
		{"MacOS/Google Chrome for Testing", 0755, "fixture executable"},
		{"Frameworks/Versions/A/file", 0644, "framework"},
		{"Frameworks/Versions/Current", os.ModeSymlink | 0777, "A"},
	} {
		h := &zip.FileHeader{Name: "chrome-mac-arm64/Google Chrome for Testing.app/Contents/" + e.path}
		h.SetMode(e.mode)
		f, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCFTInstallAndFailures(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("bundle extraction uses macOS ditto")
	}
	for _, fault := range []string{"none", "too large", "too short", "wrong digest", "bad zip", "signature"} {
		t.Run(fault, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			root := t.TempDir()
			data := fixture(t)
			if fault == "bad zip" {
				data = []byte("no zip")
			}
			p := release{"mac-arm64", int64(len(data)), fmt.Sprintf("%x", sha256.Sum256(data))}
			switch fault {
			case "too large":
				p.size--
			case "too short":
				p.size++
			case "wrong digest":
				p.digest = strings.Repeat("0", 64)
			}
			fetches, checks := 0, 0
			client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				fetches++
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
			})}
			verify := func(_ context.Context, app string) error {
				checks++
				target, err := os.Readlink(filepath.Join(app, "Contents/Frameworks/Versions/Current"))
				if err != nil || target != "A" {
					t.Fatalf("app link not preserved: %q, %v", target, err)
				}
				if fault == "signature" {
					return errors.New("fixture signature rejected")
				}
				return nil
			}
			path, notice, err := p.ensure(ctx, root, client, verify)
			entries, listErr := os.ReadDir(filepath.Join(root, "cft"))
			if listErr != nil {
				t.Fatal(listErr)
			}
			if fault != "none" {
				wantChecks := 0
				if fault == "signature" {
					wantChecks = 1
				}
				if path != "" || notice != nil || err == nil || len(entries) != 0 || checks != wantChecks {
					t.Fatalf("failure: %q %v %v; left %v; signature checks %d", path, notice, err, entries, checks)
				}
				return
			}
			if err != nil || notice == nil || notice.Version != version || len(entries) != 1 {
				t.Fatalf("install: %q %v %v; left %v", path, notice, err, entries)
			}
			installed, err := os.ReadFile(path)
			if err != nil || string(installed) != "fixture executable" {
				t.Fatalf("installed executable: %q, %v", installed, err)
			}
			next, notice, err := p.ensure(ctx, root, client, verify)
			if err != nil || next != path || notice != nil || fetches != 1 || checks != 1 {
				t.Fatalf("cache: %q %v %v; fetches %d checks %d", next, notice, err, fetches, checks)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if next, notice, err := p.install(ctx, root, client, verify, true); err != nil || next != path || notice == nil || checks != 2 {
				t.Fatal(next, notice, err, checks)
			}
		})
	}
}
