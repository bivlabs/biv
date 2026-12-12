package browser

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestShowOnlyOwnedTargetsReachOpener(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	root := t.TempDir()
	for _, f := range []string{"index.html", "note.txt"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "outside.html")
	if err := os.WriteFile(outside, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape.html")); err != nil {
		t.Fatal(err)
	}
	link := "https://example.org/article?q=one"
	dev := "http://localhost:3000/page"
	var visits Visits
	visits.Record(link)
	var opened []string
	req := ShowRequest{Workspace: root, Visits: &visits, OwnsPort: func(_ context.Context, port int) bool { return port == 3000 }, Open: func(_ context.Context, s string) error { opened = append(opened, s); return nil }}
	for _, s := range []string{link, dev, "index.html"} {
		req.URL = s
		if err := Show(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	want, err := filepath.EvalSymlinks(filepath.Join(root, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	expected := []string{link, dev, (&url.URL{Scheme: "file", Path: want}).String()}
	for _, s := range []string{"-a", "-fixture.html", "https://example.org/article?q=two", "http://localhost:3001", "https://user@example.org", "file://elsewhere/a.html", "note.txt", outside, "escape.html", "Example.app", "javascript:alert(1)", "//example.org/x.html"} {
		req.URL = s
		if err := Show(ctx, req); err == nil {
			t.Errorf("opened %q", s)
		}
	}
	if !slices.Equal(opened, expected) {
		t.Fatalf("opener calls: %v", opened)
	}
}

func TestShowOpensListedPagesOnly(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	trial := t.TempDir()
	listed, other := filepath.Join(trial, "index.html"), filepath.Join(trial, "other.html")
	for _, f := range []string{listed, other} {
		if err := os.WriteFile(f, []byte("trial"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var opened []string
	req := ShowRequest{Workspace: t.TempDir(), Pages: map[string]string{listed: trial}, Open: func(_ context.Context, s string) error { opened = append(opened, s); return nil }}
	for _, s := range []string{listed, other} {
		req.URL = s
		if err := Show(ctx, req); (err == nil) != (s == listed) {
			t.Fatalf("%s: %v", s, err)
		}
	}
	want, err := filepath.EvalSymlinks(listed)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(opened, []string{(&url.URL{Scheme: "file", Path: want}).String()}) {
		t.Fatalf("opener calls: %v", opened)
	}
}

func TestShowKeepsListedPagesInTheirCopy(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	trial, elsewhere := t.TempDir(), filepath.Join(t.TempDir(), "private.html")
	if err := os.WriteFile(elsewhere, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(trial, "index.html")
	if err := os.Symlink(elsewhere, page); err != nil {
		t.Fatal(err)
	}
	opened := 0
	req := ShowRequest{URL: page, Workspace: t.TempDir(), Pages: map[string]string{page: trial}, Open: func(context.Context, string) error { opened++; return nil }}
	if err := Show(ctx, req); err == nil || opened != 0 {
		t.Fatalf("a listed page pointing outside its copy opened: %v, %d", err, opened)
	}
}

func TestForgetRefusesActivePageAndPreservesOtherData(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	root := t.TempDir()
	m, _ := windowManager(t, root)
	if _, err := m.Open(ctx, OpenRequest{HTML: "<p>test</p>", Workspace: "w", RunID: "r", Visible: true}); err != nil {
		t.Fatal(err)
	}
	other := New(root)
	defer other.Close()
	if err := other.Forget(); err == nil {
		t.Fatal("forgot a profile held by a page")
	}
	m.closePage("w", "r")
	if err := other.Forget(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "biv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := other.Configuration(); err != nil {
		t.Fatal(err)
	}
}
