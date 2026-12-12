package runtimes

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type entry struct {
	name string
	kind byte
}

const payload = "fixture executable"

func fixture(t *testing.T, format string, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	switch format {
	case "zip":
		z := zip.NewWriter(&buf)
		for _, e := range entries {
			h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
			mode := fs.FileMode(0644)
			if e.kind == tar.TypeSymlink {
				mode |= fs.ModeSymlink
			}
			h.SetMode(mode)
			w, err := z.CreateHeader(h)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte(payload)); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
	case "tar.gz":
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		for _, e := range entries {
			h := &tar.Header{Name: e.name, Mode: 0644, Typeflag: e.kind}
			if e.kind == tar.TypeReg {
				h.Size = int64(len(payload))
			} else {
				h.Linkname = "elsewhere"
			}
			if err := tw.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			if h.Size != 0 {
				if _, err := tw.Write([]byte(payload)); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("unknown fixture format", format)
	}
	return buf.Bytes()
}

func server(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func fixtureManager(t *testing.T, dir, name, format string, data []byte, s *httptest.Server) *Manager {
	t.Helper()
	m, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.client = s.Client()
	m.releases = map[string]release{name: {
		"test-version", s.URL + "/release." + format,
		fmt.Sprintf("%x", sha256.Sum256(data)), "dist/" + name,
	}}
	m.gates = map[string]chan struct{}{name: make(chan struct{}, 1)}
	return m
}

func bounded(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func assertEmpty(t *testing.T, m *Manager, name string) {
	t.Helper()
	files, err := os.ReadDir(filepath.Join(m.dataDir, "runtimes", name))
	if err != nil || len(files) != 0 {
		t.Fatalf("expected no installed or staged files, got %v (%v)", files, err)
	}
}
