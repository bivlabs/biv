package service

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/present"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestPreviewFilesStayInsideWorkspaceAndInert(t *testing.T) {
	ws := t.TempDir()
	write := func(path, data string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	s := NewThreads(new(core.Engine), present.English)
	const plain = "<script>not interpreted as markup</script>"
	write(filepath.Join(ws, "notes.txt"), plain, 0600)
	write(filepath.Join(ws, "report.pdf"), "%PDF-1.4\n", 0600)
	for _, c := range []struct{ path, kind, mime, data string }{
		{"notes.txt", "text", "text/plain;charset=utf-8", plain},
		{"report.pdf", "pdf", "application/pdf", "%PDF-1.4\n"},
	} {
		k, v := s.filePreview(ws, c.path)
		if k != c.kind || v.MediaType != c.mime || string(v.Data) != c.data || v.URL != "" {
			t.Fatalf("%s: got %q, %+v", c.path, k, v)
		}
	}
	if err := os.Mkdir(filepath.Join(ws, "site"), 0700); err != nil {
		t.Fatal(err)
	}
	const page = "<!doctype html><p>Todo</p>"
	write(filepath.Join(ws, "site", "index.html"), page, 0600)
	if k, v := s.filePreview(ws, "site/index.html"); k != "page" || v.Page != filepath.Join(ws, "site", "index.html") || v.URL != "" || v.MediaType != "" || v.Data != nil {
		t.Fatalf("web page: got %q, %+v", k, v)
	}
	write(filepath.Join(ws, "picture.html"), "\x89PNG\r\n\x1a\n not a page", 0600)
	write(filepath.Join(ws, "tool.html"), page, 0700)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	write(outside, "do not show", 0600)
	if err := os.Symlink(outside, filepath.Join(ws, "escape.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(ws, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(ws, "Example.app"), 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(ws, "Example.app", "inside.txt"), "bundle", 0600)
	write(filepath.Join(ws, "program.txt"), "text but executable", 0700)
	write(filepath.Join(ws, "script.txt"), "#!/bin/sh\n", 0600)
	write(filepath.Join(ws, "run.command"), "echo nope", 0600)
	write(filepath.Join(ws, "fake.png"), "<html>not an image</html>", 0600)
	for _, path := range []string{"escape.txt", "escape/outside.txt", "Example.app/inside.txt", "program.txt", "script.txt", "run.command", "fake.png", "picture.html", "tool.html", "../outside.txt", outside} {
		if k, _ := s.filePreview(ws, path); k != "" {
			t.Errorf("accepted %q as %s", path, k)
		}
	}
}

func TestPreviewScreenshotRequiresLoopAndWorkspaceBlob(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := images.Open(filepath.Join(t.TempDir(), "images"))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	ref, err := store.PutScoped(t.Context(), ws, "shot.png", buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	window := browser.New(t.TempDir())
	defer window.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := window.Configure(browser.Config{Executable: exe}); err != nil {
		t.Fatal(err)
	}
	s := NewThreads(&core.Engine{Browser: window, Images: store}, present.English)
	s.PreviewWindow = window.Preview
	run := core.Run{Request: core.Request{Workspace: ws}}
	if s.PreviewKind(t.Context(), run) != nil {
		t.Fatal("non-loop turn advertises preview")
	}
	run.Request.Loop.Version = 1
	item := p.Item{Detail: &p.ItemDetail{Tool: "browser_screenshot"}}
	receipt := core.Event{BrowserAction: &core.BrowserAction{Action: "screenshot", Screenshot: &core.BrowserScreenshot{Image: ref}}}
	k, v := s.resolvePreview(t.Context(), run, item, receipt)
	if k != "image" || !bytes.Equal(v.Data, buf.Bytes()) || v.MediaType != "image/png" {
		t.Fatal("did not resolve recorded screenshot")
	}
	run.Request.Workspace, err = filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if k, _ := s.resolvePreview(t.Context(), run, item, receipt); k != "" {
		t.Fatal("served another workspace's screenshot")
	}
}
