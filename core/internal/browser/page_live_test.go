//go:build browser_live

package browser

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

func openPage(t *testing.T, m *Manager, request OpenRequest) (context.Context, PageInfo) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	t.Cleanup(cancel)
	if request.Workspace == "" {
		request.Workspace, request.RunID, request.RequestID = "/fixture", "run-1", "open"
	}
	info, err := m.Open(ctx, request)
	if err != nil {
		t.Fatalf("open %+v: %v", info, err)
	}
	return ctx, info
}

func refOf(t *testing.T, tree, line string) string {
	t.Helper()
	for row := range strings.SplitSeq(tree, "\n") {
		if strings.Contains(row, line) {
			if _, ref, ok := strings.Cut(row, "[ref="); ok {
				return strings.TrimSuffix(ref, "]")
			}
		}
	}
	t.Fatalf("no ref on a line with %q in:\n%s", line, tree)
	return ""
}

func decode(t *testing.T, shot Shot) image.Image {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(shot.Data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != shot.Width || b.Dy() != shot.Height {
		t.Fatalf("recorded %dx%d, decoded %v", shot.Width, shot.Height, b)
	}
	return img
}

func near(c color.Color, r, g, b uint8) bool {
	cr, cg, cb, _ := c.RGBA()
	diff := func(a uint32, want uint8) bool { d := int(a>>8) - int(want); return d > -24 && d < 24 }
	return diff(cr, r) && diff(cg, g) && diff(cb, b)
}

func TestPageSnapshotRefsFindTextAndStaleRefs(t *testing.T) {
	site := newFixtureSite(t)
	m := liveManager(t)
	ctx, info := openPage(t, m, OpenRequest{URL: site.URL})
	if info.Title != "Fixture index" || !info.Settled || info.View.Size != "desktop" || info.View.Theme != "light" {
		t.Fatalf("opened %+v", info)
	}
	first, err := m.Snapshot(ctx, "/fixture", "run-1", SnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`heading "Fixture heading" [level=1] [ref=s1e`, `link "Go docs" [url="https://go.dev/doc/"]`,
		`textbox "Query" [value="first"]`, `checkbox "Remember" [checked=true]`, `"Fixture article text."`} {
		if !strings.Contains(first.Tree, want) {
			t.Fatalf("snapshot lacks %q:\n%s", want, first.Tree)
		}
	}
	if first.Generation != 1 || first.Refs == 0 || len(first.SHA256) != 64 || first.Truncated {
		t.Fatalf("snapshot %+v", first)
	}
	interactive, err := m.Snapshot(ctx, "/fixture", "run-1", SnapshotRequest{Interactive: true})
	if err != nil || strings.Contains(interactive.Tree, "heading") || !strings.Contains(interactive.Tree, `button "Send"`) {
		t.Fatalf("interactive snapshot %q: %v", interactive.Tree, err)
	}
	stale := refOf(t, first.Tree, `button "Send"`)
	if _, err := m.Screenshot(ctx, "/fixture", "run-1", ShotRequest{Kind: "element", Ref: stale}); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("a ref from snapshot 1 was used on snapshot 2: %v", err)
	}
	found, err := m.Find(ctx, "/fixture", "run-1", FindRequest{Text: "send", Role: "button"})
	if err != nil || found.SnapshotTaken || found.Total != 1 || found.Matches[0].Ref != refOf(t, interactive.Tree, `button "Send"`) {
		t.Fatalf("find %+v: %v", found, err)
	}
	shot, err := m.Screenshot(ctx, "/fixture", "run-1", ShotRequest{Kind: "element", Ref: found.Matches[0].Ref})
	if err != nil || shot.Width < 20 || shot.Height < 10 || shot.Width > 200 {
		t.Fatalf("element screenshot %+v: %v", shot, err)
	}
	text, err := m.Text(ctx, "/fixture", "run-1")
	if err != nil || text.Source != "main" || !strings.Contains(text.Text, "Fixture article text.") || strings.Contains(text.Text, "Go docs") {
		t.Fatalf("main text %+v: %v", text, err)
	}
	t.Logf("SNAPSHOT_OK refs=%d lines=%d find=%s element=%dx%d", first.Refs, first.Lines, found.Matches[0].Ref, shot.Width, shot.Height)
}

func TestPageMergesSameAndCrossProcessFrames(t *testing.T) {
	site := newFixtureSite(t)
	m := liveManager(t)
	ctx, _ := openPage(t, m, OpenRequest{URL: site.URL + "/frames"})
	snapshot, err := m.Snapshot(ctx, "/fixture", "run-1", SnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Frames) != 2 || !snapshot.Frames[0].Merged || !snapshot.Frames[1].Merged ||
		snapshot.Frames[1].URL != site.cross+"/frame-cross" {
		t.Fatalf("frames %+v in:\n%s", snapshot.Frames, snapshot.Tree)
	}
	for _, want := range []string{`[frame=f1 "` + site.URL + `/frame-same"]`, `button "Inside same"`, `[frame=f2 "` + site.cross + `/frame-cross"]`, `button "Inside cross"`} {
		if !strings.Contains(snapshot.Tree, want) {
			t.Fatalf("merged tree lacks %q:\n%s", want, snapshot.Tree)
		}
	}
	found, err := m.Find(ctx, "/fixture", "run-1", FindRequest{Text: "inside cross"})
	if err != nil || found.Total != 1 || found.Matches[0].Frame != "f2" {
		t.Fatalf("find in a frame %+v: %v", found, err)
	}
	shot, err := m.Screenshot(ctx, "/fixture", "run-1", ShotRequest{Kind: "element", Ref: found.Matches[0].Ref})
	if err != nil || shot.Width != 120 || shot.Height != 40 {
		t.Fatalf("cross-process element screenshot %+v: %v", shot, err)
	}
	t.Logf("FRAMES_OK frames=%d cross_ref=%s clip=%+v", len(snapshot.Frames), found.Matches[0].Ref, *shot.Clip)
}

func TestPageScreenshotsEveryKindSizeAndTheme(t *testing.T) {
	site := newFixtureSite(t)
	m := liveManager(t)
	ctx, _ := openPage(t, m, OpenRequest{URL: site.URL + "/theme"})
	shoot := func(request ShotRequest) Shot {
		t.Helper()
		shot, err := m.Screenshot(ctx, "/fixture", "run-1", request)
		if err != nil {
			t.Fatalf("%+v: %v", request, err)
		}
		if len(shot.SHA256) != 64 || shot.Bytes != len(shot.Data) || shot.MediaType != "image/png" {
			t.Fatalf("receipt %+v", shot)
		}
		return shot
	}
	light := shoot(ShotRequest{Kind: "viewport"})
	if light.Width != 1280 || light.Height != 800 || !near(decode(t, light).At(600, 400), 255, 255, 255) {
		t.Fatalf("desktop light viewport %dx%d", light.Width, light.Height)
	}
	dark := shoot(ShotRequest{Kind: "viewport", Theme: "dark"})
	if dark.View.Theme != "dark" || !near(decode(t, dark).At(600, 400), 0, 0, 0) {
		t.Fatalf("dark theme was not emulated: %+v", dark.View)
	}
	full := shoot(ShotRequest{Kind: "full_page"})
	if full.Width != 1280 || full.Height < 3000 || full.Truncated || full.View.Theme != "dark" {
		t.Fatalf("full page %dx%d truncated=%t", full.Width, full.Height, full.Truncated)
	}
	snapshot, err := m.Snapshot(ctx, "/fixture", "run-1", SnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	box := shoot(ShotRequest{Kind: "element", Ref: refOf(t, snapshot.Tree, `"Blue box"`), Theme: "light"})
	if box.Width != 200 || box.Height != 100 || !near(decode(t, box).At(100, 50), 0, 0, 255) {
		t.Fatalf("element box %dx%d clip %+v", box.Width, box.Height, box.Clip)
	}
	zoom := shoot(ShotRequest{Kind: "region", Region: &Rect{X: 0, Y: 0, Width: 100, Height: 20}, Scale: 3})
	if zoom.Width != 300 || zoom.Height != 60 || zoom.Scale != 3 {
		t.Fatalf("zoomed region %dx%d at %v", zoom.Width, zoom.Height, zoom.Scale)
	}
	mobile := shoot(ShotRequest{Kind: "viewport", Size: "mobile"})
	if mobile.Width != 780 || mobile.Height != 1688 || !mobile.View.Mobile || mobile.View.Width != 390 {
		t.Fatalf("mobile viewport %dx%d %+v", mobile.Width, mobile.Height, mobile.View)
	}
	mobileFull := shoot(ShotRequest{Kind: "full_page"})
	if mobileFull.Width != 780 || mobileFull.Height < 6000 {
		t.Fatalf("mobile full page %dx%d", mobileFull.Width, mobileFull.Height)
	}
	t.Logf("SCREENSHOTS_OK viewport=%dx%d full=%dx%d element=%dx%d zoom=%dx%d mobile=%dx%d mobile_full=%dx%d",
		light.Width, light.Height, full.Width, full.Height, box.Width, box.Height, zoom.Width, zoom.Height,
		mobile.Width, mobile.Height, mobileFull.Width, mobileFull.Height)
}

func TestCanvasTextIsOnlyInTheScreenshot(t *testing.T) {
	site := newFixtureSite(t)
	m := liveManager(t)
	ctx, _ := openPage(t, m, OpenRequest{URL: site.URL + "/canvas"})
	snapshot, err := m.Snapshot(ctx, "/fixture", "run-1", SnapshotRequest{})
	if err != nil || strings.Contains(snapshot.Tree, "CANVAS-42") {
		t.Fatalf("canvas text in the tree: %q %v", snapshot.Tree, err)
	}
	shot, err := m.Screenshot(ctx, "/fixture", "run-1", ShotRequest{Kind: "element", Ref: refOf(t, snapshot.Tree, `"Chart"`)})
	if err != nil {
		t.Fatal(err)
	}
	img, red := decode(t, shot), 0
	for x := range shot.Width {
		for y := range shot.Height {
			if near(img.At(x, y), 0xcc, 0, 0) {
				red++
			}
		}
	}
	if shot.Width != 300 || shot.Height != 80 || red < 50 {
		t.Fatalf("canvas capture %dx%d with %d text pixels", shot.Width, shot.Height, red)
	}
}

func TestWaitsAreConditionsWithBoundedLimits(t *testing.T) {
	site := newFixtureSite(t)
	m := liveManager(t)
	ctx, _ := openPage(t, m, OpenRequest{URL: site.URL + "/late"})
	if _, err := m.Wait(ctx, "/fixture", "run-1", WaitRequest{Content: true}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-site.holdStarted:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	busy, err := m.Wait(ctx, "/fixture", "run-1", WaitRequest{NetworkIdle: true, Timeout: time.Second})
	if err == nil || busy.Met || busy.Condition != "network_idle" || busy.Limit != 1000 {
		t.Fatalf("a held request counted as idle: %+v %v", busy, err)
	}
	if missing, err := m.Wait(ctx, "/fixture", "run-1", WaitRequest{Text: "Loaded late", Timeout: time.Second}); err == nil || missing.Met {
		t.Fatalf("text that is not there was met: %+v", missing)
	}
	close(site.release)
	shown, err := m.Wait(ctx, "/fixture", "run-1", WaitRequest{Text: "Loaded late", Timeout: 20 * time.Second})
	if err != nil || !shown.Met {
		t.Fatalf("text after the request %+v: %v", shown, err)
	}
	if gone, err := m.Wait(ctx, "/fixture", "run-1", WaitRequest{TextGone: "Waiting"}); err != nil || !gone.Met {
		t.Fatalf("text gone %+v: %v", gone, err)
	}
	if idle, err := m.Wait(ctx, "/fixture", "run-1", WaitRequest{NetworkIdle: true}); err != nil || !idle.Met {
		t.Fatalf("network idle %+v: %v", idle, err)
	}
	if _, err := m.Wait(ctx, "/fixture", "run-1", WaitRequest{Text: "a", NetworkIdle: true}); err == nil {
		t.Fatal("two conditions were accepted")
	}
}

func TestPageKeepsTheRequestGateAndLocalPagesStayOffline(t *testing.T) {
	site := newFixtureSite(t)
	m := liveManager(t)
	ctx, info := openPage(t, m, OpenRequest{URL: site.URL + "/post"})
	if _, err := m.Wait(ctx, "/fixture", "run-1", WaitRequest{NetworkIdle: true}); err != nil {
		t.Fatal(err)
	}
	if info.Blocked < 1 || site.mutations.Load() != 0 {
		t.Fatalf("a page write passed the gate: blocked=%d mutations=%d", info.Blocked, site.mutations.Load())
	}
	html := `<!doctype html><html><body><h1>Local preview</h1><img src="` + site.URL + `/mutate" alt="remote">
<script>document.body.append("Executed")</script></body></html>`
	ctx, local := openPage(t, m, OpenRequest{HTML: html, Size: "mobile", Theme: "dark", Workspace: "/local", RunID: "run-2"})
	snapshot, err := m.Snapshot(ctx, "/local", "run-2", SnapshotRequest{})
	if err != nil || !strings.Contains(snapshot.Tree, `heading "Local preview"`) || strings.Contains(snapshot.Tree, "Executed") {
		t.Fatalf("local snapshot %q: %v", snapshot.Tree, err)
	}
	shot, err := m.Screenshot(ctx, "/local", "run-2", ShotRequest{Kind: "viewport"})
	if err != nil || shot.Width != 780 || local.Mode != "local" || local.View.Theme != "dark" || site.mutations.Load() != 0 {
		t.Fatalf("local page %+v shot %dx%d mutations=%d: %v", local, shot.Width, shot.Height, site.mutations.Load(), err)
	}
}

func TestAPageEndsWithItsRunAndBeforeAReadInTheSameRun(t *testing.T) {
	site := newFixtureSite(t)
	m := liveManager(t)
	run, cancel := context.WithCancel(t.Context())
	if _, err := m.Open(run, OpenRequest{URL: site.URL, Workspace: "/fixture", RunID: "run-1"}); err != nil {
		t.Fatal(err)
	}
	cancel()
	idle := func(snapshot admission.Snapshot) bool { return len(snapshot.Active) == 0 }
	ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
	defer stop()
	awaitBrowserSchedule(t, ctx, m, idle)
	if _, err := m.Snapshot(ctx, "/fixture", "run-1", SnapshotRequest{}); !errors.Is(err, ErrNoPage) {
		t.Fatalf("a page outlived its run: %v", err)
	}
	if _, err := m.Open(ctx, OpenRequest{URL: site.URL, Workspace: "/fixture", RunID: "run-3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Read(ctx, Request{URL: site.URL, Workspace: "/fixture", RunID: "run-3"}); err != nil {
		t.Fatalf("a read in the run that holds a page: %v", err)
	}
	if _, err := m.Snapshot(ctx, "/fixture", "run-3", SnapshotRequest{}); !errors.Is(err, ErrNoPage) {
		t.Fatalf("the page survived the run's read: %v", err)
	}
}
