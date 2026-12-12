package browser

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

type resourceDriver struct{ *windowDriver }

func (d resourceDriver) call(ctx context.Context, session, method string, params, out any) error {
	switch method {
	case "Page.navigate":
		d.events <- packet{Method: "Page.frameNavigated", SessionID: session, Params: json.RawMessage(fmt.Sprintf(`{"frame":{"loaderId":"n%d"}}`, d.nav+1))}
	case "Page.getResourceContent":
		return json.Unmarshal([]byte(`{"content":"cmVzb3VyY2U=","base64Encoded":true}`), out)
	}
	return d.windowDriver.call(ctx, session, method, params, out)
}

func TestLoopPromiseReopensLoadedBytesInSameOrigin(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	m, launches := windowManager(t, t.TempDir())
	launch := m.launch
	m.launch = func(ctx context.Context, exe string, args []string) (driver, error) {
		d, err := launch(ctx, exe, args)
		if err != nil {
			return nil, err
		}
		return resourceDriver{d.(*windowDriver)}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	q := OpenRequest{Workspace: t.TempDir(), RunID: "r", Dev: true, Loop: true, URL: "http://localhost:8000/path"}
	for _, loop := range []bool{true, true, false} {
		q.Loop = loop
		info, err := m.Open(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		digest := ""
		count := 2
		if loop {
			digest = fmt.Sprintf("%x", sha256.Sum256([]byte("resource")))
			count = 1
		}
		if info.DocumentSHA256 != digest || len(*launches) != count {
			t.Fatalf("loop=%t launches=%d hash=%s", loop, len(*launches), info.DocumentSHA256)
		}
	}
}

type windowDriver struct {
	pipe
	args    []string
	methods []string
	url     string
	nav     int
	session int
}

func (d *windowDriver) call(_ context.Context, session, method string, params, out any) error {
	d.methods = append(d.methods, method)
	reply := `{}`
	switch method {
	case "Target.setDiscoverTargets":
		if params.(map[string]bool)["discover"] {
			d.events <- packet{Method: "Target.targetCreated", Params: json.RawMessage(`{"targetInfo":{"type":"page","url":"about:blank","targetId":"startup"}}`)}
		}
	case "Target.createTarget":
		reply = `{"targetId":"headless"}`
	case "Target.attachToTarget":
		target := params.(map[string]any)["targetId"]
		if target != "startup" && target != "headless" {
			return fmt.Errorf("unexpected target %v", target)
		}
		d.session++
		reply = fmt.Sprintf(`{"sessionId":"s%d"}`, d.session)
	case "Page.navigate":
		d.url = params.(map[string]any)["url"].(string)
		d.nav++
		reply = fmt.Sprintf(`{"frameId":"main","loaderId":"n%d"}`, d.nav)
		for _, name := range []string{"load", "networkIdle"} {
			d.events <- packet{Method: "Page.lifecycleEvent", SessionID: session,
				Params: json.RawMessage(fmt.Sprintf(`{"name":%q,"loaderId":"n%d"}`, name, d.nav))}
		}
	case "Page.getFrameTree":
		reply = `{"frameTree":{"frame":{"id":"main"}}}`
	case "Runtime.evaluate":
		reply = fmt.Sprintf(`{"result":{"value":{"url":%q}}}`, d.url)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(reply), out)
}

func (d *windowDriver) Close() error {
	d.fail(errors.New("closed"))
	return nil
}

func windowManager(t *testing.T, root string) (*Manager, *[]*windowDriver) {
	t.Helper()
	m := New(root)
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m, InstallFakeWindowLaunch(t, m)
}

func InstallFakeWindowLaunch(t *testing.T, m *Manager) *[]*windowDriver {
	t.Helper()
	if err := saveJSON(filepath.Join(m.root, "config.json"), Config{Executable: filepath.Join(m.root, "not-an-executable")}); err != nil {
		t.Fatal(err)
	}
	var launches []*windowDriver
	m.launch = func(_ context.Context, _ string, args []string) (driver, error) {
		d := &windowDriver{pipe: pipe{done: make(chan struct{}), events: make(chan packet, 8)}, args: args}
		launches = append(launches, d)
		return d, nil
	}
	return &launches
}

func TestVisibleWindowReusesTabAcrossLocalAndDevPages(t *testing.T) {
	root := filepath.Join(t.TempDir(), "browser")
	m, launches := windowManager(t, root)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req := OpenRequest{Workspace: "ws", RunID: "run", HTML: "<p>offline</p>", Visible: true}
	if _, err := m.Open(ctx, req); err != nil {
		t.Fatal(err)
	}
	req.HTML, req.URL, req.Dev = "", "http://localhost:8080/one", true
	for _, path := range []string{"one", "two"} {
		req.URL = "http://localhost:8080/" + path
		info, err := m.Open(ctx, req)
		if err != nil || info.URL != req.URL || !info.Settled {
			t.Fatalf("reopen %s: %+v, %v", path, info, err)
		}
	}
	req.HTML, req.URL, req.Dev = "<p>local again</p>", "", false
	if _, err := m.Open(ctx, req); err != nil {
		t.Fatal(err)
	}
	if len(*launches) != 1 {
		t.Fatalf("opened %d windows", len(*launches))
	}
	d := (*launches)[0]
	if d.session != 3 {
		t.Fatalf("expected fresh gates for local → dev → local, got %d sessions", d.session)
	}
	dir := filepath.Join(root, "biv")
	if !slices.Contains(d.args, "--user-data-dir="+dir) || !slices.Contains(d.args, mockKeychain) ||
		!slices.Contains(d.args, "--force-color-profile=srgb") ||
		slices.ContainsFunc(d.args, func(s string) bool { return strings.HasPrefix(s, "--headless") }) {
		t.Fatalf("visible launch flags: %q", d.args)
	}
	if slices.Contains(d.methods, "Page.bringToFront") || slices.Contains(d.methods, "Target.createTarget") {
		t.Fatalf("created or raised another target: %v", d.methods)
	}
	if m.pages[pageKey("ws", "run")].idleDuration() != 15*time.Minute {
		t.Fatal("visible window did not select the extended idle lifetime")
	}
	stat, err := os.Stat(dir)
	if err != nil || stat.Mode().Perm() != 0700 {
		t.Fatalf("profile: %v, %v", stat, err)
	}
	snap, _ := m.Scheduling("")
	if len(snap.Active) != 1 || snap.Active[0].ExclusiveKey != dir {
		t.Fatalf("missing profile admission: %+v", snap.Active)
	}
	other, _ := windowManager(t, root)
	req.RunID = "other"
	for _, manager := range []*Manager{m, other} {
		if _, err := manager.Open(ctx, req); err == nil || err.Error() != "the browser is busy with another task" {
			t.Fatalf("contending run: %v", err)
		}
	}
	marker := filepath.Join(dir, "marker")
	if err := os.WriteFile(marker, []byte("saved"), 0600); err != nil {
		t.Fatal(err)
	}
	m.closePage("ws", "run")
	if _, err := other.Open(ctx, req); err != nil {
		t.Fatalf("next owner: %v", err)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "saved" {
		t.Fatalf("saved profile did not survive close: %q, %v", data, err)
	}
}

func TestHeadlessPageStillUsesTemporaryProfileAndShortIdle(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	m, launches := windowManager(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req := OpenRequest{Workspace: "ws", RunID: "run", Dev: true, URL: "http://localhost:8000"}
	if _, err := m.Open(ctx, req); err != nil {
		t.Fatal(err)
	}
	d := (*launches)[0]
	p := m.pages[pageKey("ws", "run")]
	if !slices.Contains(d.args, "--headless=new") || !slices.Contains(d.methods, "Page.bringToFront") ||
		p.idleDuration() != 2*time.Minute || filepath.Dir(p.dataDir) != os.TempDir() {
		t.Fatalf("legacy dev page: %v, %v, %v", d.args, d.methods, p.idleDuration())
	}
	m.closePage("ws", "run")
	if _, err := os.Stat(p.dataDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary profile survived close: %v", err)
	}
}

func TestVisibleCheckAfterEarlierRunPreview(t *testing.T) {
	m, launches := windowManager(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(m.root, "not-an-executable"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := m.Preview(ctx, "earlier-folder", "finished", Preview{MediaType: "text/plain;charset=utf-8"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Open(ctx, OpenRequest{Workspace: "new-folder", RunID: "checking", Visible: true, HTML: "check"}); err != nil {
		t.Fatalf("open after earlier preview: %v", err)
	}
	select {
	case <-(*launches)[0].done:
	default:
		t.Fatal("previous preview driver still open")
	}
}

func TestCheckWindowEndAndReopen(t *testing.T) {
	m, launches := windowManager(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req := OpenRequest{Workspace: "ws", RunID: "one", Visible: true, Dev: true, URL: "http://localhost:8080/"}
	launch := m.launch
	m.launch = func(ctx context.Context, exe string, args []string) (driver, error) {
		d, err := launch(ctx, exe, args)
		return handoffDriver{driver: d}, err
	}
	if _, err := m.Open(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := m.EndChecks("other-folder", "one"); err != nil {
		t.Fatal(err)
	}
	if err := m.EndChecks("ws", "different-run"); err != nil {
		t.Fatal(err)
	}
	snap, err := m.Snapshot(ctx, "ws", "one", SnapshotRequest{})
	if err != nil || snap.Refs != 1 {
		t.Fatalf("snapshot: %+v, %v", snap, err)
	}
	if err := m.EndChecks("ws", "one"); err != nil {
		t.Fatal(err)
	}
	ref := SnapshotRequest{Ref: fmt.Sprintf("s%de1", snap.Generation)}
	if _, err := m.Snapshot(ctx, "ws", "one", ref); !errors.Is(err, ErrNoPage) {
		t.Fatalf("ref on closed page: %v", err)
	}
	for _, run := range []string{"two", "one"} {
		req.RunID = run
		if _, err := m.Open(ctx, req); err != nil {
			t.Fatalf("open %s: %v", run, err)
		}
		if run == "one" {
			if _, err := m.Snapshot(ctx, "ws", run, ref); !errors.Is(err, ErrStaleRef) {
				t.Fatalf("old ref on new page: %v", err)
			}
		}
		if err := m.EndChecks("ws", run); err != nil {
			t.Fatal(err)
		}
	}
	if len(*launches) != 3 {
		t.Fatalf("got %d launches", len(*launches))
	}
}

func TestCheckWindowEndPreservesSignIn(t *testing.T) {
	m, launches := windowManager(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(m.root, "not-an-executable"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	m.allowLocal = true
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := m.Open(ctx, OpenRequest{Workspace: "ws", RunID: "one", Visible: true, Masked: true, URL: "https://example.test/"}); err != nil {
		t.Fatal(err)
	}
	if err := m.EndChecks("ws", "one"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Open(ctx, OpenRequest{Workspace: "ws", RunID: "other", Visible: true, HTML: "check"}); err == nil {
		t.Fatal("another check displaced sign-in")
	}
	if !m.PageMasked("ws", "one") || len(*launches) != 1 {
		t.Fatal("sign-in window did not survive")
	}
}

func TestCheckWindowBecomesOwnerPreview(t *testing.T) {
	m, launches := windowManager(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run, end := context.WithCancel(ctx)
	defer end()
	if _, err := m.Open(run, OpenRequest{Workspace: "ws", RunID: "one", Visible: true, HTML: "check"}); err != nil {
		t.Fatal(err)
	}
	stopOldRun := m.pages[pageKey("ws", "one")].stopRun
	if err := m.Preview(ctx, "ws", "one", Preview{MediaType: "text/plain;charset=utf-8"}); err != nil {
		t.Fatal(err)
	}
	if stopOldRun() {
		t.Fatal("preview still had the check's run-end callback")
	}
	if err := m.EndChecks("ws", "one"); err != nil {
		t.Fatal(err)
	}
	end()
	if len(*launches) != 1 || m.Forget() == nil {
		t.Fatal("preview lost the original window or its profile lock")
	}
	select {
	case <-(*launches)[0].done:
		t.Fatal("preview driver closed")
	default:
	}
}

func TestOwnerPreviewBecomesCheckWindow(t *testing.T) {
	m, launches := windowManager(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(m.root, "not-an-executable"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run, end := context.WithCancel(ctx)
	defer end()
	if err := m.Preview(ctx, "ws", "one", Preview{MediaType: "text/plain;charset=utf-8"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Open(run, OpenRequest{Workspace: "ws", RunID: "one", Visible: true, HTML: "check"}); err != nil {
		t.Fatal(err)
	}
	if len(*launches) != 1 {
		t.Fatal("check did not reuse preview window")
	}
	if _, err := m.Open(ctx, OpenRequest{Workspace: "ws", RunID: "two", Visible: true, HTML: "next"}); err == nil {
		t.Fatal("check still yielded the profile as if it were a preview")
	}
	end()
	awaitBrowserSchedule(t, ctx, m, func(s admission.Snapshot) bool { return len(s.Active) == 0 })
	if _, err := m.Open(ctx, OpenRequest{Workspace: "ws", RunID: "two", Visible: true, HTML: "next"}); err != nil {
		t.Fatalf("profile not released at check run end: %v", err)
	}
}
