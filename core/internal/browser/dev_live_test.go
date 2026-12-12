//go:build browser_live

package browser

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type devSite struct {
	*httptest.Server
	other *httptest.Server
	stole atomic.Int64
}

const cleanPage = `<!doctype html><html><head><title>Clean</title><style>
body{margin:0;font:16px sans-serif;background:#fff;color:#111} main{padding:24px;max-width:600px}
</style></head><body><main><h1>Clean page</h1><p>Readable text on a white page.</p>
<p>A second paragraph.</p><button>Go</button></main></body></html>`

func newDevSite(t *testing.T) *devSite {
	t.Helper()
	site := &devSite{}
	site.other = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		site.stole.Add(1)
		io.WriteString(w, "stolen")
	}))
	t.Cleanup(site.other.Close)
	mux := http.NewServeMux()
	page := func(path, body string) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, strings.ReplaceAll(body, "{{other}}", site.other.URL))
		})
	}
	mux.HandleFunc("GET /api/ok", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "fine") })
	mux.HandleFunc("POST /api/save", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "saved") })
	page("/app", `<!doctype html><html><head><title>Dev app</title><style>
body{margin:0;font:16px sans-serif;background:#fff;color:#111} main{padding:24px}
</style></head><body><main><h1>Counter</h1><p id="status">Clicked 0</p>
<button id="inc">Add one</button>
<label>Name <input id="name" value="first"></label>
<label>Size <select id="size"><option value="s">Small</option><option value="l">Large</option></select></label>
<p id="echo">Nothing yet</p><div style="height:2000px"></div>
<script>
let n = 0;
document.getElementById("inc").addEventListener("click", () => {
  n++; document.getElementById("status").textContent = "Clicked " + n;
  fetch("/api/save", {method: "POST", body: String(n)});
});
document.getElementById("name").addEventListener("input", e => { document.getElementById("echo").textContent = "Name: " + e.target.value; });
document.getElementById("size").addEventListener("change", e => { document.getElementById("echo").textContent = "Size: " + e.target.value; });
fetch("{{other}}/steal").catch(() => {});
fetch("https://example.com/beacon").catch(() => {});
fetch("/api/ok").then(r => r.text()).then(t => { document.body.dataset.api = t; });
</script></main></body></html>`)
	page("/console", `<!doctype html><html><head><title>Console</title></head><body><button id="log">Log again</button><script>
console.error("fixture failure", 42);
console.warn("fixture warning");
setTimeout(() => { throw new Error("fixture uncaught"); }, 0);
fetch("/missing");
document.getElementById("log").addEventListener("click", () => console.error("after click"));
</script></body></html>`)
	page("/overlap", `<!doctype html><html><head><title>Overlap</title><style>
body{margin:0;font:16px sans-serif;color:#111;background:#fff} .row{display:flex;padding:20px}
section{width:200px;height:60px} .second{margin-left:-80px;background:#cde}
.stage{position:relative;margin:20px;height:60px} .cover{position:absolute;left:0;top:0;width:300px;height:60px;background:rgba(0,0,0,.3)}
</style></head><body><div class="row"><section aria-label="First">First</section><section class="second" aria-label="Second">Second</section></div>
<div class="stage"><button>Under</button><div class="cover" role="dialog" aria-label="Promo"></div></div></body></html>`)
	page("/clipped", `<!doctype html><html><head><title>Clipped</title><style>
body{margin:0;font:16px sans-serif;color:#111;background:#fff} .box{margin:20px;width:120px;height:40px;overflow:hidden;white-space:nowrap}
</style></head><body><div class="box">This label is much too long to fit inside its box</div></body></html>`)
	page("/wide", `<!doctype html><html><head><title>Wide</title><style>body{margin:0;color:#111;background:#fff}</style></head>
<body><p>Fits</p><div class="banner" style="width:1600px;height:20px">Too wide</div></body></html>`)
	page("/contrast", `<!doctype html><html><head><title>Contrast</title><style>body{margin:0;font:16px sans-serif;background:#fff}</style></head><body>
<p style="color:#999">Low contrast text</p><p style="color:#888">Small grey text</p>
<h2 style="font-size:30px;font-weight:700;color:#888">Large grey heading</h2><p style="color:#111">Fine text</p>
<button disabled style="color:#ccc">Disabled</button></body></html>`)
	page("/motion", `<!doctype html><html><head><title>Motion</title><style>
body{margin:0;background:#fff} @keyframes slide{from{transform:translateX(0)}to{transform:translateX(600px)}}
.box{width:80px;height:80px;background:#c00;animation:slide 1s linear infinite alternate}
</style></head><body><div class="box"></div></body></html>`)
	page("/static", `<!doctype html><html><head><title>Static</title><style>
body{margin:0;background:#fff} .box{width:80px;height:80px;background:#c00}
</style></head><body><div class="box"></div></body></html>`)
	page("/clean", cleanPage)
	site.Server = httptest.NewServer(mux)
	t.Cleanup(site.Close)
	return site
}

func TestDevPageActsByRefAndRefusesOtherOrigins(t *testing.T) {
	site := newDevSite(t)
	m := liveManager(t)
	ctx, info := openPage(t, m, OpenRequest{URL: site.URL + "/app", Dev: true})
	if info.Mode != "dev" || info.Origin != site.URL || info.Title != "Dev app" || !info.Settled || info.Blocked < 2 {
		t.Fatalf("opened %+v", info)
	}
	if site.stole.Load() != 0 {
		t.Fatal("the page reached another origin")
	}
	console, err := m.Console(ctx, "/fixture", "run-1", ConsoleRequest{})
	if err != nil {
		t.Fatal(err)
	}
	refused := 0
	for _, entry := range console.Entries {
		if entry.Kind == "request_refused" && (strings.HasPrefix(entry.URL, site.other.URL) || strings.HasPrefix(entry.URL, "https://example.com")) {
			refused++
		}
	}
	if refused != 2 {
		t.Fatalf("refused requests not reported: %+v", console.Entries)
	}
	first, err := m.Snapshot(ctx, "/fixture", "run-1", SnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	button := refOf(t, first.Tree, `button "Add one"`)
	clicked, err := m.Act(ctx, "/fixture", "run-1", ActRequest{Action: "click", Ref: button})
	if err != nil || !clicked.Settled || clicked.Navigated || clicked.Snapshot.Generation != 2 || !strings.Contains(clicked.Snapshot.Tree, `"Clicked 1"`) {
		t.Fatalf("click %+v: %v", clicked, err)
	}
	if clicked.Target == nil || *clicked.Target != (Target{Role: "button", Name: "Add one"}) {
		t.Fatalf("the click's element was named %+v", clicked.Target)
	}
	if _, err := m.Act(ctx, "/fixture", "run-1", ActRequest{Action: "click", Ref: button}); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("a ref from snapshot 1 was clicked after the action's snapshot 2: %v", err)
	}
	typed, err := m.Act(ctx, "/fixture", "run-1", ActRequest{Action: "type", Ref: refOf(t, clicked.Snapshot.Tree, `textbox "Name"`), Text: "second", Clear: true})
	if err != nil || !strings.Contains(typed.Snapshot.Tree, `textbox "Name" [value="second"]`) || !strings.Contains(typed.Snapshot.Tree, `"Name: second"`) {
		t.Fatalf("type %+v: %v", typed.Snapshot.Tree, err)
	}
	selected, err := m.Act(ctx, "/fixture", "run-1", ActRequest{Action: "select", Ref: refOf(t, typed.Snapshot.Tree, `combobox "Size"`), Value: "Large"})
	if err != nil || !strings.Contains(selected.Snapshot.Tree, `"Size: l"`) || selected.Detail != `selected "Large" (value "l") in `+selected.Ref {
		t.Fatalf("select %+v: %v", selected, err)
	}
	keyed, err := m.Act(ctx, "/fixture", "run-1", ActRequest{Action: "key", Ref: refOf(t, selected.Snapshot.Tree, `button "Add one"`), Key: "Enter"})
	if err != nil || !strings.Contains(keyed.Snapshot.Tree, `"Clicked 2"`) {
		t.Fatalf("Enter on the button %+v: %v", keyed.Snapshot.Tree, err)
	}
	if hovered, err := m.Act(ctx, "/fixture", "run-1", ActRequest{Action: "hover", Ref: refOf(t, keyed.Snapshot.Tree, `heading "Counter"`)}); err != nil ||
		!strings.HasPrefix(hovered.Detail, "pointer over") {
		t.Fatalf("hover %+v: %v", hovered, err)
	}
	if scrolled, err := m.Act(ctx, "/fixture", "run-1", ActRequest{Action: "scroll", DY: 200}); err != nil ||
		!strings.HasSuffix(scrolled.Detail, "page scrolled to 0,200") {
		t.Fatalf("scroll %+v: %v", scrolled, err)
	}
	if site.stole.Load() != 0 {
		t.Fatal("an action reached another origin")
	}
	t.Logf("DEV_ACT_OK refused=%d generation=%d", refused, keyed.Snapshot.Generation)
}

func TestDevActionsAndConsoleStayOffPublicPages(t *testing.T) {
	site := newFixtureSite(t)
	m := liveManager(t)
	ctx, info := openPage(t, m, OpenRequest{URL: site.URL})
	if info.Mode != "fresh" {
		t.Fatalf("opened %+v", info)
	}
	snapshot, err := m.Snapshot(ctx, "/fixture", "run-1", SnapshotRequest{Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Act(ctx, "/fixture", "run-1", ActRequest{Action: "click", Ref: refOf(t, snapshot.Tree, `button "Send"`)}); err == nil ||
		!strings.Contains(err.Error(), "dev-server pages only") {
		t.Fatalf("a public page was clicked: %v", err)
	}
	if _, err := m.Console(ctx, "/fixture", "run-1", ConsoleRequest{}); err == nil {
		t.Fatal("a public page's console was read")
	}
	if _, err := m.Layout(ctx, "/fixture", "run-1", nil); err == nil {
		t.Fatal("a public page was checked")
	}
	if _, err := m.Open(ctx, OpenRequest{URL: "https://example.com:8443/", Dev: true, Workspace: "/fixture", RunID: "run-1"}); err == nil {
		t.Fatal("a public host opened as a dev server")
	}
}

func TestDevConsoleReportsProblemsSinceAMark(t *testing.T) {
	site := newDevSite(t)
	m := liveManager(t)
	ctx, _ := openPage(t, m, OpenRequest{URL: site.URL + "/console", Dev: true})
	waited, err := m.Wait(ctx, "/fixture", "run-1", WaitRequest{NetworkIdle: true})
	if err != nil || !waited.Met {
		t.Fatalf("wait %+v: %v", waited, err)
	}
	read, err := m.Console(ctx, "/fixture", "run-1", ConsoleRequest{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, entry := range read.Entries {
		seen[entry.Kind+":"+entry.Level+":"+entry.Text] = true
		if entry.Kind == "http_error" && entry.Status == 404 && strings.HasSuffix(entry.URL, "/missing") {
			seen["404"] = true
		}
	}
	for _, want := range []string{"console:error:fixture failure 42", "console:warning:fixture warning", "404"} {
		if !seen[want] {
			t.Fatalf("console lacks %q: %+v", want, read.Entries)
		}
	}
	thrown := false
	for key := range seen {
		thrown = thrown || strings.HasPrefix(key, "exception:error:") && strings.Contains(key, "fixture uncaught")
	}
	if !thrown || read.Errors < 3 || read.Warnings != 1 {
		t.Fatalf("console %+v", read)
	}
	snapshot, err := m.Snapshot(ctx, "/fixture", "run-1", SnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Act(ctx, "/fixture", "run-1", ActRequest{Action: "click", Ref: refOf(t, snapshot.Tree, `button "Log again"`)}); err != nil {
		t.Fatal(err)
	}
	after, err := m.Console(ctx, "/fixture", "run-1", ConsoleRequest{Since: read.Mark})
	if err != nil || after.Total != 1 || after.Entries[0].Text != "after click" || after.Mark != read.Mark+1 {
		t.Fatalf("since mark %d: %+v %v", read.Mark, after, err)
	}
}

func TestVisualBaselineSavesThenMatchesThenSeesTheChange(t *testing.T) {
	site := newDevSite(t)
	m := liveManager(t)
	ctx, _ := openPage(t, m, OpenRequest{URL: site.URL + "/app", Dev: true})
	request := BaselineRequest{Name: "app-home", Shot: ShotRequest{Kind: "viewport"}, Tolerance: DefaultTolerance}
	first, err := m.Baseline(ctx, "/fixture", "run-1", request)
	if err != nil || first.Status != "saved" || !first.Saved || len(first.Diff) != 0 || first.Baseline.SHA256 != first.Capture.SHA256 {
		t.Fatalf("first %+v: %v", first, err)
	}
	same, err := m.Baseline(ctx, "/fixture", "run-1", request)
	if err != nil || same.Status != "same" || same.Saved || same.DiffPixels != 0 || same.DiffRatio != 0 || len(same.Diff) != 0 {
		t.Fatalf("same %+v: %v", same, err)
	}
	snapshot, err := m.Snapshot(ctx, "/fixture", "run-1", SnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Act(ctx, "/fixture", "run-1", ActRequest{Action: "click", Ref: refOf(t, snapshot.Tree, `button "Add one"`)}); err != nil {
		t.Fatal(err)
	}
	changed, err := m.Baseline(ctx, "/fixture", "run-1", request)
	if err != nil || changed.Status != "changed" || changed.DiffPixels == 0 || changed.DiffRatio <= 0 || changed.DiffRatio > 0.05 ||
		len(changed.Regions) == 0 || len(changed.Diff) == 0 || changed.DiffType != "image/png" || changed.Saved {
		t.Fatalf("changed %+v: %v", changed, err)
	}
	if _, err := decodeNRGBA(changed.Diff); err != nil {
		t.Fatal(err)
	}
	updated, err := m.Baseline(ctx, "/fixture", "run-1", BaselineRequest{Name: "app-home", Shot: ShotRequest{Kind: "viewport"}, Update: true})
	if err != nil || updated.Status != "changed" || !updated.Saved {
		t.Fatalf("update %+v: %v", updated, err)
	}
	if again, err := m.Baseline(ctx, "/fixture", "run-1", request); err != nil || again.Status != "same" {
		t.Fatalf("after update %+v: %v", again, err)
	}
	if _, err := m.Baseline(ctx, "/fixture", "run-1", BaselineRequest{Name: "app-home", Shot: ShotRequest{Kind: "viewport", Size: "mobile"}}); err == nil {
		t.Fatal("a mobile capture was compared with a desktop baseline")
	}
	t.Logf("VISUAL_BASELINE_OK ratio=%.5f regions=%d", changed.DiffRatio, len(changed.Regions))
}

func TestVisualLayoutFindsOverlapClippingAndOverflow(t *testing.T) {
	site := newDevSite(t)
	m := liveManager(t)
	ctx, _ := openPage(t, m, OpenRequest{URL: site.URL + "/overlap", Dev: true})
	overlap, err := m.Layout(ctx, "/fixture", "run-1", nil)
	if err != nil || overlap.Pass || overlap.Totals["overlaps"] < 2 || overlap.HorizontalOverflow {
		t.Fatalf("overlap %+v: %v", overlap, err)
	}
	snapshot, err := m.Snapshot(ctx, "/fixture", "run-1", SnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	refs := []string{refOf(t, snapshot.Tree, `region "First"`), refOf(t, snapshot.Tree, `region "Second"`)}
	byRef, err := m.Layout(ctx, "/fixture", "run-1", refs)
	if err != nil || len(byRef.Overlaps) != 1 || byRef.Overlaps[0].Ref != refs[0] || byRef.Overlaps[0].OtherRef != refs[1] ||
		byRef.Overlaps[0].Amount != 80*60 {
		t.Fatalf("overlap by ref %+v: %v", byRef.Overlaps, err)
	}
	if first, second := byRef.Overlaps[0].Target, byRef.Overlaps[0].OtherTarget; first == nil || second == nil ||
		*first != (Target{Role: "region", Name: "First"}) || *second != (Target{Role: "region", Name: "Second"}) {
		t.Fatalf("the overlapping elements were named %+v and %+v", first, second)
	}
	under, err := m.Act(ctx, "/fixture", "run-1", ActRequest{Action: "click", Ref: refOf(t, snapshot.Tree, `button "Under"`)})
	var covered *CoveredError
	if !errors.As(err, &covered) || !strings.Contains(err.Error(), "covered") {
		t.Fatalf("a covered button was clicked: %v", err)
	}
	if covered.Cover == nil || *covered.Cover != (Target{Role: "dialog", Name: "Promo"}) ||
		under.Target == nil || *under.Target != (Target{Role: "button", Name: "Under"}) {
		t.Fatalf("the refused click named %+v covered by %+v", under.Target, covered.Cover)
	}
	ctx, _ = openPage(t, m, OpenRequest{URL: site.URL + "/clipped", Dev: true})
	clipped, err := m.Layout(ctx, "/fixture", "run-1", nil)
	if err != nil || clipped.Pass || clipped.Totals["clipped"] != 1 || !strings.Contains(clipped.Clipped[0].Element, "div.box") {
		t.Fatalf("clipped %+v: %v", clipped, err)
	}
	ctx, _ = openPage(t, m, OpenRequest{URL: site.URL + "/wide", Dev: true})
	wide, err := m.Layout(ctx, "/fixture", "run-1", nil)
	if err != nil || wide.Pass || !wide.HorizontalOverflow || wide.Totals["overflowing"] != 1 || !strings.Contains(wide.Overflowing[0].Element, "div.banner") {
		t.Fatalf("wide %+v: %v", wide, err)
	}
	ctx, _ = openPage(t, m, OpenRequest{URL: site.URL + "/clean", Dev: true})
	clean, err := m.Layout(ctx, "/fixture", "run-1", nil)
	if err != nil || !clean.Pass || clean.Checked == 0 {
		t.Fatalf("clean %+v: %v", clean, err)
	}
	t.Logf("VISUAL_LAYOUT_OK overlaps=%d clipped=%d overflowing=%d clean_checked=%d",
		overlap.Totals["overlaps"], clipped.Totals["clipped"], wide.Totals["overflowing"], clean.Checked)
}

func TestVisualContrastFindsLowContrastText(t *testing.T) {
	site := newDevSite(t)
	m := liveManager(t)
	ctx, _ := openPage(t, m, OpenRequest{URL: site.URL + "/contrast", Dev: true})
	report, err := m.Contrast(ctx, "/fixture", "run-1", nil)
	if err != nil || report.Pass || report.Totals["failing"] != 2 {
		t.Fatalf("contrast %+v: %v", report, err)
	}
	failing := map[string]ContrastFinding{}
	for _, finding := range report.Failing {
		failing[finding.Text] = finding
	}
	low, small := failing["Low contrast text"], failing["Small grey text"]
	if low.Ratio < 2.8 || low.Ratio > 2.9 || low.Color != "#999999" || low.Background != "#ffffff" || low.Required != 4.5 ||
		small.Ratio < 3.5 || small.Ratio > 3.6 || failing["Large grey heading"].Text != "" || failing["Disabled"].Text != "" {
		t.Fatalf("findings %+v", report.Failing)
	}
	ctx, _ = openPage(t, m, OpenRequest{URL: site.URL + "/clean", Dev: true})
	clean, err := m.Contrast(ctx, "/fixture", "run-1", nil)
	if err != nil || !clean.Pass || clean.Checked < 3 {
		t.Fatalf("clean %+v: %v", clean, err)
	}
	t.Logf("VISUAL_CONTRAST_OK low=%.2f small=%.2f clean_checked=%d", low.Ratio, small.Ratio, clean.Checked)
}

func TestVisualMotionSeesAnimationAndNotAStaticPage(t *testing.T) {
	site := newDevSite(t)
	m := liveManager(t)
	request := MotionRequest{Shot: ShotRequest{Kind: "region", Region: &Rect{Width: 800, Height: 100}, Scale: 1},
		Frames: 4, Interval: 150 * time.Millisecond, Tolerance: DefaultTolerance}
	ctx, _ := openPage(t, m, OpenRequest{URL: site.URL + "/motion", Dev: true})
	moving, err := m.Motion(ctx, "/fixture", "run-1", request)
	if err != nil || !moving.Moving || moving.Distinct < 3 || len(moving.Frames) != 4 || moving.ChangedArea == nil ||
		len(moving.Sheet) == 0 || moving.Frames[3].AtMS < 3*150 {
		t.Fatalf("moving %+v: %v", moving, err)
	}
	for _, frame := range moving.Frames[1:] {
		if frame.Changed == 0 || len(frame.Regions) == 0 {
			t.Fatalf("frame %+v did not change", frame)
		}
	}
	ctx, _ = openPage(t, m, OpenRequest{URL: site.URL + "/static", Dev: true})
	still, err := m.Motion(ctx, "/fixture", "run-1", request)
	if err != nil || still.Moving || still.Distinct != 1 || still.ChangedArea != nil {
		t.Fatalf("static %+v: %v", still, err)
	}
	t.Logf("VISUAL_MOTION_OK distinct=%d area=%+v", moving.Distinct, *moving.ChangedArea)
}
