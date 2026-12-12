package browser

import (
	"encoding/json"
	"image"
	"image/color"
	"strings"
	"testing"
)

func TestDevTargetsAreLoopbackPortsAndTheGateKeepsToThem(t *testing.T) {
	for raw, want := range map[string]string{
		"http://127.0.0.1:5173/":       "http://127.0.0.1:5173",
		"http://LOCALHOST:3000/a?b=c":  "http://localhost:3000",
		"https://127.0.0.1:8443/admin": "https://127.0.0.1:8443",
	} {
		origin, _, err := DevTarget(raw)
		if err != nil || origin != want || !IsDevURL(raw) {
			t.Fatalf("%s: origin %q, err %v", raw, origin, err)
		}
	}
	for _, raw := range []string{"http://127.0.0.1/", "http://example.com:80/", "ftp://127.0.0.1:21/",
		"http://user:pw@127.0.0.1:5173/", "http://[::1]:5173/", "http://127.0.0.1:0/", "http://127.0.0.1:70000/"} {
		if _, _, err := DevTarget(raw); err == nil {
			t.Fatalf("%s was accepted as a dev server", raw)
		}
	}
	if IsDevURL("https://example.com/") {
		t.Fatal("a public URL counted as a dev server")
	}
	p := &Page{origin: "http://127.0.0.1:5173"}
	for raw, want := range map[string]bool{
		"http://127.0.0.1:5173/api": true, "http://localhost:5173/src/main.ts": true, "data:text/plain,x": true,
		"blob:http://127.0.0.1:5173/abc": true, "http://127.0.0.1:5174/": false, "https://127.0.0.1:5173/": false,
		"https://example.com/x": false, "http://user@127.0.0.1:5173/": false,
	} {
		if p.allowDev(raw) != want {
			t.Fatalf("gate for %s: want %t", raw, want)
		}
	}
	if err := (Policy{Caller: "work", Modes: []string{"fresh", "local", "dev"}, MaxReads: 2, Priority: "background"}).Validate(); err != nil {
		t.Fatalf("mode dev refused: %v", err)
	}
}

func TestActionRequestsAndKeysAreChecked(t *testing.T) {
	for _, bad := range []ActRequest{{Action: "click"}, {Action: "type", Ref: "s1e1"}, {Action: "select", Ref: "s1e1"},
		{Action: "key", Key: "Hyper+x"}, {Action: "scroll"}, {Action: "drag", Ref: "s1e1"}} {
		if bad.validate() == nil {
			t.Fatalf("%+v was accepted", bad)
		}
	}
	for spec, want := range map[string]struct {
		name, code, text string
		modifiers        int
	}{
		"Enter": {"Enter", "Enter", "\r", 0}, "Shift+Tab": {"Tab", "Tab", "", 8}, "a": {"a", "KeyA", "a", 0},
		"Shift+a": {"A", "KeyA", "A", 8}, "Control+a": {"a", "KeyA", "", 2}, "+": {"+", "", "+", 0}, "Shift++": {"+", "", "+", 8},
	} {
		k, modifiers, err := parseKey(spec)
		if err != nil || k.name != want.name || k.code != want.code || k.text != want.text || modifiers != want.modifiers {
			t.Fatalf("%s: %+v %d %v", spec, k, modifiers, err)
		}
	}
}

func TestConsoleKeepsTheNewestEntriesAndReadsSinceAMark(t *testing.T) {
	l := &consoleLog{}
	event := func(method, params string) packet { return packet{Method: method, Params: json.RawMessage(params)} }
	for _, e := range []packet{
		event("Runtime.consoleAPICalled", `{"type":"error","args":[{"type":"string","value":"boom"},{"type":"number","value":3,"description":"3"}],"stackTrace":{"callFrames":[{"url":"http://127.0.0.1:1/app.js","lineNumber":9}]}}`),
		event("Runtime.consoleAPICalled", `{"type":"log","args":[{"type":"string","value":"ignored"}]}`),
		event("Runtime.consoleAPICalled", `{"type":"warning","args":[{"type":"string","value":"careful"}]}`),
		event("Runtime.exceptionThrown", `{"exceptionDetails":{"text":"Uncaught","url":"http://127.0.0.1:1/app.js","lineNumber":0,"exception":{"type":"object","description":"Error: thrown"}}}`),
		event("Network.responseReceived", `{"type":"Fetch","response":{"url":"http://127.0.0.1:1/missing","status":404,"statusText":"Not Found"}}`),
		event("Network.responseReceived", `{"type":"Document","response":{"url":"http://127.0.0.1:1/","status":200}}`),
		event("Log.entryAdded", `{"entry":{"source":"network","level":"error","text":"Failed to load resource"}}`),
		event("Log.entryAdded", `{"entry":{"source":"javascript","level":"error","text":"CSP violation"}}`),
	} {
		if err := l.record(e); err != nil {
			t.Fatal(err)
		}
	}
	read := l.read(ConsoleRequest{Limit: 50})
	kinds := []string{}
	for _, e := range read.Entries {
		kinds = append(kinds, e.Kind+":"+e.Level+":"+e.Text)
	}
	want := "console:error:boom 3|console:warning:careful|exception:error:Error: thrown|http_error:error:404 Not Found (Fetch)|log:error:CSP violation"
	if strings.Join(kinds, "|") != want || read.Mark != 5 || read.Errors != 4 || read.Warnings != 1 ||
		read.Entries[0].Line != 10 || read.Entries[3].URL != "http://127.0.0.1:1/missing" {
		t.Fatalf("entries %s mark %d errors %d warnings %d", strings.Join(kinds, "|"), read.Mark, read.Errors, read.Warnings)
	}
	if after := l.read(ConsoleRequest{Since: read.Mark, Limit: 50}); after.Total != 0 || after.Mark != 5 {
		t.Fatalf("nothing came after the mark, got %+v", after)
	}
	for range consoleKeep + 10 {
		l.add(ConsoleEntry{Kind: "console", Level: "warning", Text: "more"})
	}
	late := l.read(ConsoleRequest{Since: read.Mark, Limit: 20})
	if late.Lost != 10 || late.Total != consoleKeep || len(late.Entries) != 20 || !late.Truncated ||
		late.Entries[19].Seq != late.Mark || late.Mark != 5+consoleKeep+10 {
		t.Fatalf("bounded read %+v", late)
	}
}

func filled(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return img
}

func TestPixelDiffCountsChangedPixelsAndFindsTheirRegions(t *testing.T) {
	older := filled(200, 100, color.NRGBA{250, 250, 250, 255})
	same := diffPixels(older, filled(200, 100, color.NRGBA{252, 250, 248, 255}), DefaultTolerance, true)
	if same.Changed != 0 || len(same.Regions) != 0 || same.Pixels != 20000 {
		t.Fatalf("a difference within tolerance counted: %+v", same.Regions)
	}
	newer := filled(200, 100, color.NRGBA{250, 250, 250, 255})
	for y := 10; y < 30; y++ {
		for x := 20; x < 60; x++ {
			newer.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 255})
		}
	}
	for y := 70; y < 80; y++ {
		for x := 150; x < 170; x++ {
			newer.SetNRGBA(x, y, color.NRGBA{0, 0, 255, 255})
		}
	}
	diff := diffPixels(older, newer, DefaultTolerance, true)
	if diff.Changed != 40*20+20*10 || len(diff.Regions) != 2 ||
		!diff.Regions[0].Overlaps(image.Rect(20, 10, 60, 30)) || !diff.Regions[1].Overlaps(image.Rect(150, 70, 170, 80)) {
		t.Fatalf("changed %d regions %v", diff.Changed, diff.Regions)
	}
	if diff.Image.NRGBAAt(30, 15) != (color.NRGBA{255, 0, 0, 255}) || diff.Image.NRGBAAt(100, 50).R == 255 && diff.Image.NRGBAAt(100, 50).G == 0 {
		t.Fatalf("diff image does not mark the change in red")
	}
	css := cssRects(diff.Regions[:1], 2)
	if css[0].X != float64(diff.Regions[0].Min.X)/2 || css[0].Width != float64(diff.Regions[0].Dx())/2 {
		t.Fatalf("css rect %+v from %v", css[0], diff.Regions[0])
	}
	sheet, columns := contactSheet([]*image.NRGBA{older, newer, older, newer}, [][]image.Rectangle{nil, diff.Regions, nil, nil})
	if columns != 3 || sheet.Rect.Dx() != 3*200+4*sheetGap || sheet.Rect.Dy() != 2*100+3*sheetGap {
		t.Fatalf("sheet %v with %d columns", sheet.Rect, columns)
	}
	if shrunk := shrink(newer, 100, 50); shrunk.NRGBAAt(15, 7) != (color.NRGBA{0, 0, 0, 255}) {
		t.Fatalf("shrinking lost the dark block: %v", shrunk.NRGBAAt(15, 7))
	}
}
