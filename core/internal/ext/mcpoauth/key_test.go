package mcpoauth

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/credentials"
	"github.com/bivlabs/biv/core/internal/ext/mcpclient"
)

func TestKeptKeyIsTheServicesToken(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "vault")
	key := "pv" + rand.Text()
	s := New(credentials.New(dir), func(context.Context, string) error { t.Error("browser opened"); return nil })
	cfg := mcpclient.Config{Name: "desk", URL: "https://desk.example/mcp"}
	if err := s.KeepKey(ctx, cfg.URL, []byte(key)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Token(ctx, cfg); err != nil || got != key {
		t.Fatalf("token %q %v", got, err)
	}
	if got, err := s.Token(ctx, mcpclient.Config{Name: "other", URL: "https://other.example/mcp"}); err != nil || got != "" {
		t.Fatalf("another address got %q %v", got, err)
	}
	if _, err := s.Authorize(ctx, cfg, nil, key); err == nil {
		t.Fatal("a refused key was replaced")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), key) {
			t.Fatalf("%s holds the key in the clear", e.Name())
		}
	}
	if err := s.KeepKey(ctx, "http://desk.example/mcp", []byte(key)); err == nil {
		t.Fatal("a key was kept for a plain remote address")
	}
}
