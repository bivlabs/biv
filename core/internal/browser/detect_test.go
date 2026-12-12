package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"slices"
	"testing"
	"time"
)

type sweepDriver struct {
	*windowDriver
	width    int
	theme    string
	widths   []int
	themes   []string
	darkLook bool
	hideErr  bool
	hidden   bool
	shotWhen []bool
	layout   map[int]any
	facts    map[int]any
	texts    map[int]any
	tree     map[int][]axNode
	boxes    map[int]map[string]any
	paint    map[int]*image.NRGBA
}

func (d *sweepDriver) call(ctx context.Context, session, method string, params, out any) error {
	reply := func(v any) error { return remarshal(v, out) }
	switch method {
	case "Emulation.setDeviceMetricsOverride":
		d.width = params.(map[string]any)["width"].(int)
		d.widths = append(d.widths, d.width)
		return nil
	case "Emulation.setEmulatedMedia":
		d.theme = params.(map[string]any)["features"].([]map[string]string)[0]["value"]
		d.themes = append(d.themes, d.theme)
		return nil
	case "Accessibility.getFullAXTree":
		return reply(map[string]any{"nodes": d.tree[d.width]})
	case "DOM.resolveNode":
		return reply(map[string]any{"object": map[string]any{"objectId": fmt.Sprint(params.(map[string]any)["backendNodeId"])}})
	case "Page.getLayoutMetrics":
		img := d.paint[d.width]
		if img == nil {
			return reply(map[string]any{"cssContentSize": map[string]any{"width": 0, "height": 0}})
		}
		return reply(map[string]any{"cssContentSize": map[string]any{"width": img.Rect.Dx(), "height": img.Rect.Dy()}})
	case "Page.captureScreenshot":
		d.shotWhen = append(d.shotWhen, d.hidden)
		var data bytes.Buffer
		if err := png.Encode(&data, d.paint[d.width]); err != nil {
			return err
		}
		return reply(map[string]any{"data": base64.StdEncoding.EncodeToString(data.Bytes())})
	case "Runtime.callFunctionOn":
		call := params.(map[string]any)
		args := call["arguments"].([]map[string]any)
		var value any
		switch call["functionDeclaration"] {
		case sweepColors:
			value = "light"
			if d.darkLook {
				value = d.theme
			}
		case layoutCheck:
			value = d.layout[d.width]
		case sweepFactsScript:
			value = d.facts[d.width]
		case sweepTextsScript:
			value = d.texts[d.width]
		case sweepHide:
			if d.hideErr {
				return reply(map[string]any{"exceptionDetails": map[string]any{"text": "adoptedStyleSheets refused"}})
			}
			d.hidden, value = args[0]["value"].(bool), true
		case sweepNodeBoxes:
			var boxes []any
			for _, arg := range args[1:] {
				boxes = append(boxes, d.boxes[d.width][arg["objectId"].(string)])
			}
			value = boxes
		default:
			return d.windowDriver.call(ctx, session, method, params, out)
		}
		if value == nil {
			value = map[string]any{}
		}
		return reply(map[string]any{"result": map[string]any{"value": value}})
	}
	return d.windowDriver.call(ctx, session, method, params, out)
}

func sweepOpen(t *testing.T, d *sweepDriver, size, theme string) (*Manager, context.Context) {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	m, _ := windowManager(t, t.TempDir())
	launch := m.launch
	m.launch = func(ctx context.Context, exe string, args []string) (driver, error) {
		inner, err := launch(ctx, exe, args)
		d.windowDriver = inner.(*windowDriver)
		return d, err
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	if _, err := m.Open(ctx, OpenRequest{Workspace: "ws", RunID: "run", Dev: true, URL: "http://localhost:8000/", Size: size, Theme: theme}); err != nil {
		t.Fatal(err)
	}
	return m, ctx
}

func sweepBox(x, y, w, h float64) map[string]any {
	return map[string]any{"x": x, "y": y, "width": w, "height": h}
}

func sweepTargets(targets ...map[string]any) map[string]any {
	return map[string]any{"targets": targets}
}

func sweepTargetFact(element string, box map[string]any, inline, ua bool) map[string]any {
	return map[string]any{"element": element, "box": box, "inline": inline, "ua_sized": ua}
}

func sweepKinds(v SweepView) map[string][]string {
	kinds := map[string][]string{}
	for _, f := range v.Findings {
		kinds[f.Kind] = append(kinds[f.Kind], f.Element)
	}
	return kinds
}

func sweepFind(v SweepView, element string) SweepFinding {
	for _, f := range v.Findings {
		if f.Element == element {
			return f
		}
	}
	return SweepFinding{}
}

func TestSweepLayoutReportsEachKindAtItsWidth(t *testing.T) {
	facts390 := sweepTargets(
		sweepTargetFact("button.icon", sweepBox(0, 0, 40, 40), false, false),
		sweepTargetFact("button.big", sweepBox(40, 0, 48, 48), false, false),
		sweepTargetFact("a.in-text", sweepBox(0, 100, 30, 16), true, false),
		sweepTargetFact("a.in-text-b", sweepBox(34, 100, 30, 16), true, false),
		sweepTargetFact("input.check", sweepBox(0, 120, 13, 13), false, true))
	facts390["texts"] = []any{
		map[string]any{"element": "p.fine", "text": "fine print", "size": 11},
		map[string]any{"element": "p.ok", "text": "ok", "size": 12},
		map[string]any{"element": "p.ko", "text": "작은 글씨", "size": 12.5},
		map[string]any{"element": "p.ko-ok", "text": "한글", "size": 13}}
	d := &sweepDriver{
		layout: map[int]any{
			390: map[string]any{"horizontal": true, "documentWidth": 420, "totals": map[string]int{"overflowing": 1},
				"overflowing": []any{map[string]any{"kind": "overflow", "element": "div.wide", "amount": 30, "box": sweepBox(0, 0, 420, 10)}}},
			1440: map[string]any{"horizontal": true, "documentWidth": 1500, "totals": map[string]int{}}},
		facts: map[int]any{390: facts390, 1440: sweepTargets(
			sweepTargetFact("button.close", sweepBox(0, 0, 20, 20), false, false),
			sweepTargetFact("button.next", sweepBox(22, 0, 20, 20), false, false),
			sweepTargetFact("a.tag", sweepBox(500, 0, 20, 20), false, false),
			sweepTargetFact("a.in-text", sweepBox(600, 0, 30, 16), true, false),
			sweepTargetFact("a.in-text-b", sweepBox(620, 0, 30, 16), true, false))},
		tree: map[int][]axNode{390: {node("root", "", "RootWebArea", "", 99, "a", "b", "c", "e"),
			node("a", "root", "textbox", "", 31), node("b", "root", "button", "Send", 32),
			node("c", "root", "link", "", 33), node("e", "root", "checkbox", "Agree", 34)}},
		boxes: map[int]map[string]any{390: {
			"31": map[string]any{"element": "input#email", "box": sweepBox(0, 300, 200, 30)},
			"33": map[string]any{"element": "a.icon", "box": sweepBox(0, 400, 30, 30)}}},
	}
	m, ctx := sweepOpen(t, d, "", "")
	report, err := LayoutSweep(ctx, m, "ws", "run")
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Views) != 2 || report.Views[0].Width != 390 || report.Views[1].Width != 1440 || report.Dark || report.Pass || report.Check != "layout" {
		t.Fatalf("report %+v", report)
	}
	phone, wide := report.Views[0], report.Views[1]
	want := map[string][]string{"overflow": {"div.wide"}, "tiny_text": {"p.fine", "p.ko"}, "small_target": {"button.icon"},
		"unlabeled": {"input#email"}, "unnamed": {"a.icon"}}
	for kind, elements := range want {
		if got := sweepKinds(phone)[kind]; !slices.Equal(got, elements) || phone.Totals[kind] != len(elements) {
			t.Fatalf("390 %s: %v (totals %v)", kind, got, phone.Totals)
		}
	}
	if len(sweepKinds(phone)) != len(want) {
		t.Fatalf("390 kinds %v", sweepKinds(phone))
	}
	for element, limits := range map[string][2]float64{"p.fine": {11, 12}, "p.ko": {12.5, 13}, "button.icon": {40, 44}} {
		if f := sweepFind(phone, element); f.Value != limits[0] || f.Limit != limits[1] {
			t.Fatalf("390 %s: %+v", element, f)
		}
	}
	if got := sweepKinds(wide); len(got) != 2 || !slices.Equal(got["small_target"], []string{"button.close", "button.next"}) ||
		!slices.Equal(got["overflow"], []string{"html"}) || sweepFind(wide, "html").Value != 60 || sweepFind(wide, "button.close").Limit != 24 {
		t.Fatalf("1440 kinds %v: %+v", got, wide.Findings)
	}
	if report.Totals["small_target"] != 3 || report.Totals["overflow"] != 2 {
		t.Fatalf("totals %v", report.Totals)
	}
}

func TestSweepCleanPageReportsNothing(t *testing.T) {
	clean := sweepTargets(sweepTargetFact("button.go", sweepBox(0, 0, 48, 48), false, false))
	clean["texts"] = []any{map[string]any{"element": "p.ok", "text": "ok", "size": 12}, map[string]any{"element": "p.ko", "text": "한글", "size": 13}}
	paint := image.NewNRGBA(image.Rect(0, 0, 390, 200))
	for i := range paint.Pix {
		paint.Pix[i] = 255
	}
	d := &sweepDriver{facts: map[int]any{390: clean, 1440: clean}, paint: map[int]*image.NRGBA{390: paint},
		texts: map[int]any{390: map[string]any{"checked": 1, "texts": []any{sweepTextFact("p.body", [4]float64{0, 0, 0, 1}, sweepBox(0, 0, 100, 20), false)}}}}
	m, ctx := sweepOpen(t, d, "", "")
	for _, sweep := range []func(context.Context, *Manager, string, string) (SweepReport, error){LayoutSweep, ContrastSweep} {
		report, err := sweep(ctx, m, "ws", "run")
		if err != nil || !report.Pass || len(report.Totals) != 0 || len(report.Views) != 2 {
			t.Fatalf("%s %+v: %v", report.Check, report, err)
		}
		for _, v := range report.Views {
			if len(v.Findings) != 0 || len(v.Totals) != 0 {
				t.Fatalf("%s at %d: %+v", report.Check, v.Width, v)
			}
		}
	}
}

func TestSweepPutsThePageBackAtItsOwnSize(t *testing.T) {
	d := &sweepDriver{}
	m, ctx := sweepOpen(t, d, "desktop", "dark")
	opened := len(d.widths)
	report, err := LayoutSweep(ctx, m, "ws", "run")
	if err != nil {
		t.Fatal(err)
	}
	measured := d.widths[opened:]
	if !slices.Contains(measured, 390) || !slices.Contains(measured, 1440) || measured[len(measured)-1] != 1280 ||
		d.themes[len(d.themes)-1] != "dark" || report.View.Width != 1280 || report.View.Theme != "dark" {
		t.Fatalf("widths %v themes %v view %+v", measured, d.themes, report.View)
	}
}

func TestSweepMeasuresDarkOnlyWhenThePageHasIt(t *testing.T) {
	for _, dark := range []bool{false, true} {
		d := &sweepDriver{darkLook: dark}
		m, ctx := sweepOpen(t, d, "", "")
		report, err := LayoutSweep(ctx, m, "ws", "run")
		if err != nil {
			t.Fatal(err)
		}
		var views []string
		for _, v := range report.Views {
			views = append(views, fmt.Sprint(v.Width, v.Theme))
		}
		want := []string{"390light", "1440light"}
		if dark {
			want = append(want, "390dark", "1440dark")
		}
		if report.Dark != dark || !slices.Equal(views, want) {
			t.Fatalf("dark look %t: dark %t views %v", dark, report.Dark, views)
		}
	}
}

func sweepTextFact(element string, color [4]float64, rect map[string]any, image bool) map[string]any {
	return map[string]any{"element": element, "text": element, "size": 16, "color": color, "opacity": 1,
		"background": [4]float64{255, 255, 255, 1}, "image": image, "box": rect, "rects": []any{rect}}
}

func TestSweepContrastReadsThePaintedBackground(t *testing.T) {
	paint := image.NewNRGBA(image.Rect(0, 0, 390, 300))
	for y := range 300 {
		for x := range 390 {
			c := color.NRGBA{255, 255, 255, 255}
			switch {
			case y < 40:
				v := uint8(220 + 35*x/390)
				c = color.NRGBA{v, v, v, 255}
			case y >= 100 && y < 140 && (x+y)%34 == 0:
				c = color.NRGBA{255, 255, 255, 255}
			case y >= 100 && y < 140:
				c = color.NRGBA{0, 0, 0, 255}
			}
			paint.SetNRGBA(x, y, c)
		}
	}
	white, black, grey := [4]float64{255, 255, 255, 1}, [4]float64{0, 0, 0, 1}, [4]float64{200, 200, 200, 1}
	texts := []any{
		sweepTextFact("h1.hero", white, sweepBox(0, 0, 200, 40), false),
		sweepTextFact("p.specks", white, sweepBox(0, 100, 200, 40), false),
		sweepTextFact("p.photo", black, sweepBox(0, 700, 200, 20), true),
		sweepTextFact("p.below", grey, sweepBox(0, 800, 200, 20), false),
	}
	texts[0].(map[string]any)["background"] = [4]float64{0, 0, 80, 1}
	d := &sweepDriver{paint: map[int]*image.NRGBA{390: paint}, texts: map[int]any{390: map[string]any{"checked": 4, "texts": texts}}}
	m, ctx := sweepOpen(t, d, "", "")
	report, err := ContrastSweep(ctx, m, "ws", "run")
	if err != nil {
		t.Fatal(err)
	}
	phone := report.Views[0]
	if got := sweepKinds(phone); !phone.Painted || !slices.Equal(got["low_contrast"], []string{"h1.hero", "p.below"}) ||
		!slices.Equal(got["undetermined"], []string{"p.photo"}) || len(got) != 2 {
		t.Fatalf("painted %t kinds %v", phone.Painted, got)
	}
	if hero := sweepFind(phone, "h1.hero"); hero.Value >= 1.5 || hero.Limit != 4.5 {
		t.Fatalf("hero %+v", hero)
	}
	if !slices.Equal(d.shotWhen, []bool{true}) || d.hidden {
		t.Fatalf("captures while hidden %v, hidden after %t", d.shotWhen, d.hidden)
	}
}

func TestSweepContrastFallsBackWhenTheLettersCannotBeHidden(t *testing.T) {
	texts := []any{sweepTextFact("p.grey", [4]float64{200, 200, 200, 1}, sweepBox(0, 0, 100, 20), false),
		sweepTextFact("p.photo", [4]float64{0, 0, 0, 1}, sweepBox(0, 40, 100, 20), true)}
	d := &sweepDriver{hideErr: true, texts: map[int]any{390: map[string]any{"checked": 2, "texts": texts}}}
	m, ctx := sweepOpen(t, d, "", "")
	report, err := ContrastSweep(ctx, m, "ws", "run")
	if err != nil {
		t.Fatal(err)
	}
	phone := report.Views[0]
	if got := sweepKinds(phone); phone.Painted || phone.PaintError == "" || len(d.shotWhen) != 0 ||
		!slices.Equal(got["low_contrast"], []string{"p.grey"}) || !slices.Equal(got["undetermined"], []string{"p.photo"}) {
		t.Fatalf("view %+v kinds %v", phone, got)
	}
}

func TestSweepBoundsFindingsPerKindAndWidth(t *testing.T) {
	var texts []any
	for i := range 25 {
		texts = append(texts, map[string]any{"element": fmt.Sprintf("span.n%d", i), "text": "x", "size": 9})
	}
	d := &sweepDriver{facts: map[int]any{390: map[string]any{"texts": texts}}}
	m, ctx := sweepOpen(t, d, "", "")
	report, err := LayoutSweep(ctx, m, "ws", "run")
	if err != nil {
		t.Fatal(err)
	}
	if phone := report.Views[0]; len(phone.Findings) != sweepPerKind || phone.Totals["tiny_text"] != 25 || report.Totals["tiny_text"] != 25 {
		t.Fatalf("findings %d totals %v", len(phone.Findings), phone.Totals)
	}
}

func TestSweepCJKIsMostlyHangulHanOrKana(t *testing.T) {
	for text, want := range map[string]bool{"작은 글씨": true, "日本語のテキスト": true, "Hello 世界": false, "fine print": false, "12:30": false} {
		if got := sweepCJK(text); got != want {
			t.Fatalf("%q: %t", text, got)
		}
	}
}
