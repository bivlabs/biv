package protocol

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

const (
	actionHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shotImage  = `{"id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","media_type":"image/png","bytes":4096,"width":780,"height":1688}`
	diffImage  = `{"id":"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc","media_type":"image/png","bytes":2048,"width":1280,"height":800}`
	sheetImage = `{"id":"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd","media_type":"image/png","bytes":3072,"width":1280,"height":1600}`
	mobileDark = `{"size":"mobile","width":390,"height":844,"device_scale":2,"mobile":true,"theme":"dark"}`
)

func browserActionEvent(t *testing.T, action, summary string) Event {
	t.Helper()
	body := `{"tool_call_id":"call-7","caller":"work","action":"` + action + `","arguments":{"native_arg":9007199254740993},` +
		`"url":"http://127.0.0.1:5173/",` + summary + `"at":"2026-11-18T00:00:00Z","elapsed_ms":84,"native_field":{"kept":true}}`
	var event Event
	if err := json.Unmarshal([]byte(`{"sequence":4,"run_id":"run","kind":"browser_action","browser_action":`+body+`}`), &event); err != nil {
		t.Fatal(err)
	}
	return event
}

func TestBrowserActionDecodesEveryKindAndKeepsUnknownFields(t *testing.T) {
	for _, tc := range []struct {
		action  string
		summary string
		check   func(BrowserAction) bool
		images  int
		line    string
	}{
		{"open", `"server":{"origin":"http://127.0.0.1:5173","port":5173,"process_id":"p1","pid":4242,"run_id":"run"},` +
			`"page":{"mode":"dev","requested_url":"http://127.0.0.1:5173/","url":"http://127.0.0.1:5173/","title":"App","view":` + mobileDark +
			`,"settled":true,"blocked_requests":0,"opened_at":"2026-11-18T00:00:00Z"},`,
			func(a BrowserAction) bool {
				return a.Page.Mode == "dev" && a.Page.View.Size == "mobile" && a.Server != nil && a.Server.PID == 4242 && a.Server.Port == 5173
			}, 0, "open · dev · http://127.0.0.1:5173/ · mobile · dark · dev server pid 4242"},
		{"snapshot", `"snapshot":{"generation":2,"lines":40,"refs":12,"truncated":false,"frames":[{"frame":"f1","merged":true}],"sha256":"` + actionHash + `"},`,
			func(a BrowserAction) bool {
				return a.Snapshot.Generation == 2 && a.Snapshot.Refs == 12 && len(a.Snapshot.Frames) == 1
			},
			0, "snapshot · 40 lines · 12 refs"},
		{"find", `"find":{"generation":2,"snapshot_taken":false,"total":3,"refs":["s2e1","s2e4","s2e9"]},`,
			func(a BrowserAction) bool {
				return a.Find.Total == 3 && slices.Equal(a.Find.Refs, []string{"s2e1", "s2e4", "s2e9"})
			},
			0, "find · 3 matches"},
		{"text", `"text":{"source":"main","bytes":1200,"sha256":"` + actionHash + `","truncated":true},`,
			func(a BrowserAction) bool { return a.Text.Source == "main" && a.Text.Truncated }, 0, "text · main · 1200 bytes · truncated"},
		{"screenshot", `"screenshot":{"media_type":"image/png","bytes":4096,"width":780,"height":1688,"sha256":"` + actionHash +
			`","kind":"viewport","scale":1,"view":` + mobileDark + `,"url":"http://127.0.0.1:5173/","truncated":false,"taken_at":"2026-11-18T00:00:00Z","image":` + shotImage + `},`,
			func(a BrowserAction) bool {
				s := a.Screenshot
				return s.Kind == "viewport" && s.View.Theme == "dark" && s.View.DeviceScale == 2 && s.Image.ID == strings.Repeat("b", 64)
			}, 1, "screenshot · mobile · dark · 780x1688"},
		{"wait", `"wait":{"condition":"text","value":"Saved","met":true,"elapsed_ms":320,"limit_ms":5000},`,
			func(a BrowserAction) bool { return a.Wait.Met && a.Wait.LimitMS == 5000 }, 0, "wait · text · met · 320 ms"},
		{"act", `"act":{"action":"click","ref":"s2e4","detail":"clicked button \"Save\"","settled":true,"navigated":false,"generation":3,"refs":14,"sha256":"` + actionHash + `"},`,
			func(a BrowserAction) bool { return a.Act.Action == "click" && a.Act.Generation == 3 }, 0, "act · click · s2e4"},
		{"console", `"console":{"since":0,"mark":7,"total":7,"shown":7,"errors":2,"warnings":1,"lost":0,"sha256":"` + actionHash + `"},`,
			func(a BrowserAction) bool { return a.Console.Errors == 2 && a.Console.Mark == 7 }, 0, "console · 2 errors · 1 warnings"},
		{"baseline", `"baseline":{"name":"home","status":"changed","saved":false,"diff_ratio":0.0125,"diff_pixels":12800,"pixels":1024000,"regions":2,` +
			`"baseline_sha256":"` + actionHash + `","capture_sha256":"` + actionHash + `","diff":` + diffImage + `},`,
			func(a BrowserAction) bool {
				return a.Baseline.Status == "changed" && a.Baseline.Diff != nil && a.Baseline.Regions == 2
			},
			1, "baseline · home · changed · 1.25% differs"},
		{"layout", `"layout":{"checked":120,"totals":{"overlaps":1,"clipped":0},"pass":false,"sha256":"` + actionHash + `"},`,
			func(a BrowserAction) bool { return !a.Layout.Pass && a.Layout.Totals["overlaps"] == 1 }, 0, "layout · fail · 120 checked"},
		{"contrast", `"contrast":{"checked":48,"totals":{"failing":0,"undetermined":2},"pass":true,"sha256":"` + actionHash + `"},`,
			func(a BrowserAction) bool { return a.Contrast.Pass && a.Contrast.Totals["undetermined"] == 2 }, 0, "contrast · pass · 48 checked"},
		{"motion", `"motion":{"frames":["` + actionHash + `","` + actionHash + `"],"interval_ms":200,"moving":true,"distinct_frames":2,"sheet":` + sheetImage + `},`,
			func(a BrowserAction) bool {
				return a.Motion.Moving && a.Motion.Distinct == 2 && a.Motion.IntervalMS == 200
			},
			1, "motion · moving · 2 frames"},
		{"open", `"error":"nothing listens on port 5173",`,
			func(a BrowserAction) bool { return a.Page == nil && a.Error != "" }, 0, "open failed: nothing listens on port 5173"},
		{"pdf", `"pdf":{"pages":3},`, func(a BrowserAction) bool { return a.Action == "pdf" }, 0, "pdf"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			event := browserActionEvent(t, tc.action, tc.summary)
			action, err := DecodeBrowserAction(event)
			if err != nil {
				t.Fatal(err)
			}
			if action.ToolCallID != "call-7" || action.Caller != "work" || action.ElapsedMS != 84 || !tc.check(action) {
				t.Fatalf("typed summary differs: %+v", action)
			}
			if got := len(action.Images()); got != tc.images {
				t.Fatalf("stored images %d, want %d", got, tc.images)
			}
			if got := action.Summary(); got != tc.line {
				t.Fatalf("summary %q, want %q", got, tc.line)
			}
			for _, encoded := range []func() ([]byte, error){
				func() ([]byte, error) { return json.Marshal(action) },
				func() ([]byte, error) { return json.Marshal(event) },
			} {
				data, err := encoded()
				if err != nil || !strings.Contains(string(data), `"native_field":{"kept":true}`) ||
					!strings.Contains(string(data), "9007199254740993") {
					t.Fatalf("unknown fields were lost: %s %v", data, err)
				}
			}
		})
	}
}

func TestBrowserActionRefusesInconsistentRecords(t *testing.T) {
	screenshot := `"screenshot":{"media_type":"image/png","bytes":4096,"width":780,"height":1688,"sha256":"` + actionHash +
		`","kind":"viewport","scale":1,"view":` + mobileDark + `,"url":"http://127.0.0.1:5173/","truncated":false,"taken_at":"2026-11-18T00:00:00Z","image":` + shotImage + `},`
	for name, tc := range map[string]struct{ action, summary string }{
		"missing summary":         {"screenshot", ""},
		"another action's record": {"snapshot", `"snapshot":{"generation":1,"lines":1,"refs":0,"truncated":false,"sha256":"` + actionHash + `"},` + screenshot},
		"size differs from image": {"screenshot", strings.Replace(screenshot, `"width":780`, `"width":390`, 1)},
		"invalid stored image":    {"screenshot", strings.Replace(screenshot, strings.Repeat("b", 64), "not-a-digest", 1)},
		"server outside an open":  {"console", `"server":{"origin":"x","port":1,"process_id":"p","pid":1,"run_id":"r"},"console":{"since":0,"mark":0,"total":0,"shown":0,"errors":0,"warnings":0,"lost":0,"sha256":"` + actionHash + `"},`},
		"invalid action name":     {"Open Page", ""},
		"invalid baseline diff": {"baseline", `"baseline":{"name":"home","status":"changed","saved":false,"diff_ratio":0.5,"diff_pixels":1,"pixels":2,"regions":1,` +
			`"baseline_sha256":"` + actionHash + `","capture_sha256":"` + actionHash + `","diff":` + strings.Replace(diffImage, strings.Repeat("c", 64), "not-a-digest", 1) + `},`},
		"invalid motion sheet": {"motion", `"motion":{"frames":["` + actionHash + `"],"interval_ms":200,"moving":false,"distinct_frames":1,"sheet":` +
			strings.Replace(sheetImage, strings.Repeat("d", 64), "not-a-digest", 1) + `},`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeBrowserAction(browserActionEvent(t, tc.action, tc.summary)); !errors.Is(err, ErrProtocol) {
				t.Fatalf("inconsistent record accepted: %v", err)
			}
		})
	}
	var other Event
	if err := json.Unmarshal([]byte(`{"sequence":1,"run_id":"run","kind":"browser_read","browser_action":{}}`), &other); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeBrowserAction(other); !errors.Is(err, ErrProtocol) {
		t.Fatalf("another event kind decoded as a browser action: %v", err)
	}
}

func TestBrowserActionDecodesTargetsCoverAndCheckItems(t *testing.T) {
	act := browserActionEvent(t, "act", `"target":{"role":"button","name":"Press"},"covered_by":{"role":"dialog","name":"Cookies"},`+
		`"act":{"action":"click","ref":"s2e4","detail":"","settled":true,"navigated":false,"generation":3,"refs":14,"sha256":"`+actionHash+`"},`)
	a, err := DecodeBrowserAction(act)
	if err != nil || a.Target == nil || *a.Target != (BrowserTarget{Role: "button", Name: "Press"}) ||
		a.CoveredBy == nil || *a.CoveredBy != (BrowserTarget{Role: "dialog", Name: "Cookies"}) {
		t.Fatalf("act target = %+v, covered by %+v, err %v", a.Target, a.CoveredBy, err)
	}
	contrast := browserActionEvent(t, "contrast", `"contrast":{"checked":40,"totals":{"failing":1},"pass":false,"sha256":"`+actionHash+`",`+
		`"items":[{"kind":"failing","ref":"s2e4","target":{"role":"button","name":"Send"},"other_ref":"s2e5","other":{"role":"link","name":"Help"}}]},`)
	c, err := DecodeBrowserAction(contrast)
	if err != nil || len(c.Contrast.Items) != 1 {
		t.Fatalf("contrast items = %+v, err %v", c.Contrast, err)
	}
	item := c.Contrast.Items[0]
	if item.Kind != "failing" || item.Ref != "s2e4" || item.OtherRef != "s2e5" || item.Target.Name != "Send" || item.Other.Role != "link" {
		t.Fatalf("item = %+v", item)
	}
	raw, err := json.Marshal(c)
	if err != nil || !strings.Contains(string(raw), `"other_ref":"s2e5"`) || !strings.Contains(string(raw), `"native_field":{"kept":true}`) {
		t.Fatalf("record not kept whole: %s, %v", raw, err)
	}
}
