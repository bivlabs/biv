//go:build browser_live

package browser

import (
	"context"
	"testing"
	"time"
)

func TestVisiblePagePixelsAndWindowReuse(t *testing.T) {
	m := liveManager(t)
	t.Cleanup(func() { _ = m.Close() })
	t.Setenv("TMPDIR", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	req := OpenRequest{Workspace: "fixture", RunID: "run", HTML: "<style>html{background:#123456}</style>"}
	capture := func() Shot {
		t.Helper()
		if _, err := m.Open(ctx, req); err != nil {
			t.Fatal(err)
		}
		shot, err := m.Screenshot(ctx, req.Workspace, req.RunID, ShotRequest{Kind: "viewport"})
		if err != nil {
			t.Fatal(err)
		}
		if !near(decode(t, shot).At(100, 100), 0x12, 0x34, 0x56) {
			t.Fatal("the document's background did not render")
		}
		return shot
	}
	headless := capture()
	req.Visible = true
	visible := capture()
	if visible.SHA256 != headless.SHA256 {
		t.Fatalf("visible and headless baseline differ: %s vs %s", visible.SHA256, headless.SHA256)
	}
	windowID := func() int {
		t.Helper()
		var window struct{ WindowID int }
		err := m.action(ctx, req.Workspace, req.RunID, func(ctx context.Context, p *Page) error {
			return p.conn.call(ctx, "", "Browser.getWindowForTarget", map[string]string{"targetId": p.target}, &window)
		})
		if err != nil {
			t.Fatal(err)
		}
		return window.WindowID
	}
	id := windowID()
	req.HTML += "<title>Second</title>"
	if info, err := m.Open(ctx, req); err != nil || info.Title != "Second" || windowID() != id {
		t.Fatalf("second document did not reuse the window: %+v, %v", info, err)
	}
}
