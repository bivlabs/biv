package browser

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

type styleDriver struct {
	*sweepDriver
	layers  []*styleLayer
	style   map[int]any
	pressed []string
	hides   []int
}

type styleLayer struct {
	fact   map[string]any
	closes bool
	gone   bool
	hidden bool
}

func (d *styleDriver) shown() []*styleLayer {
	var out []*styleLayer
	for _, l := range d.layers {
		if !l.gone && !l.hidden {
			out = append(out, l)
		}
	}
	return out
}

func (d *styleDriver) call(ctx context.Context, session, method string, params, out any) error {
	if method != "Runtime.callFunctionOn" {
		return d.sweepDriver.call(ctx, session, method, params, out)
	}
	call := params.(map[string]any)
	args := call["arguments"].([]map[string]any)
	var value any = true
	switch call["functionDeclaration"] {
	case consentLayersScript:
		var facts []any
		for _, l := range d.shown() {
			facts = append(facts, l.fact)
		}
		value = map[string]any{"width": 1280, "height": 800, "layers": facts}
	case consentPress:
		o := args[0]["value"].(map[string]int)
		l := d.shown()[o["layer"]]
		d.pressed = append(d.pressed, l.fact["controls"].([]map[string]any)[o["control"]]["name"].(string))
		l.gone = l.closes
	case consentHide:
		for _, l := range d.layers {
			l.hidden = false
		}
		layers, _ := args[0]["value"].(map[string]any)["layers"].([]int)
		shown := d.shown()
		for _, i := range layers {
			shown[i].hidden = true
		}
		d.hides = append(d.hides, len(layers))
	case styleFactsScript:
		value = d.style[d.width]
		if value == nil {
			value = map[string]any{}
		}
	default:
		return d.sweepDriver.call(ctx, session, method, params, out)
	}
	return remarshal(map[string]any{"result": map[string]any{"value": value}}, out)
}

func styleOpen(t *testing.T, d *styleDriver, request OpenRequest) (*Manager, context.Context) {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	if d.sweepDriver == nil {
		d.sweepDriver = &sweepDriver{}
	}
	if d.paint == nil {
		d.paint = map[int]*image.NRGBA{}
	}
	for _, width := range []int{390, 1440} {
		if d.paint[width] == nil {
			d.paint[width] = styleFill(8, 8, color.NRGBA{255, 255, 255, 255})
		}
	}
	m, _ := windowManager(t, t.TempDir())
	m.allowLocal = true
	if request.Visible {
		if err := os.WriteFile(filepath.Join(m.root, "not-an-executable"), nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	launch := m.launch
	m.launch = func(ctx context.Context, exe string, args []string) (driver, error) {
		inner, err := launch(ctx, exe, args)
		d.windowDriver = inner.(*windowDriver)
		return d, err
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	request.Workspace, request.RunID = "ws", "run"
	if _, err := m.Open(ctx, request); err != nil {
		t.Fatal(err)
	}
	return m, ctx
}

var (
	styleFresh   = OpenRequest{URL: "https://reference.test/"}
	styleWindow  = OpenRequest{URL: "https://reference.test/", Visible: true, Masked: true}
	styleDevPage = OpenRequest{URL: "http://localhost:8000/", Dev: true}
)

func styleFill(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func styleBanner(text string, closes bool, controls ...map[string]any) *styleLayer {
	return &styleLayer{closes: closes, fact: map[string]any{"element": "div.consent", "text": text,
		"box": sweepBox(0, 700, 1280, 100), "controls": controls}}
}

func styleButton(name string) map[string]any { return map[string]any{"name": name} }

func TestStyleDeclinesAConsentBannerOnAFreshPage(t *testing.T) {
	for _, closes := range []bool{true, false} {
		d := &styleDriver{layers: []*styleLayer{styleBanner("We use cookies to improve this site.", closes,
			styleButton("Accept all"), styleButton("Settings"), styleButton("Reject all"))}}
		m, ctx := styleOpen(t, d, styleFresh)
		report, err := MeasureStyle(ctx, m, "ws", "run")
		if err != nil {
			t.Fatal(err)
		}
		hides := []int{0}
		if !closes {
			hides = []int{1, 0}
		}
		if report.Consent != consentDeclined || !slices.Equal(d.pressed, []string{"Reject all"}) || !slices.Equal(d.hides, hides) ||
			d.layers[0].hidden || len(report.Views) != 2 {
			t.Fatalf("closes %t: consent %q pressed %v hides %v", closes, report.Consent, d.pressed, d.hides)
		}
	}
}

func TestStyleHidesABannerItMayNotDecline(t *testing.T) {
	link := styleButton("Reject all")
	link["link"] = true
	for name, tc := range map[string]struct {
		page     OpenRequest
		controls []map[string]any
	}{
		"no decline":     {styleFresh, []map[string]any{styleButton("Accept all"), styleButton("Manage choices"), styleButton("OK")}},
		"decline link":   {styleFresh, []map[string]any{styleButton("Accept all"), link}},
		"dev page":       {styleDevPage, []map[string]any{styleButton("Reject all")}},
		"visible window": {styleWindow, []map[string]any{styleButton("Reject all")}},
	} {
		d := &styleDriver{layers: []*styleLayer{styleBanner("Cookie settings: we and our partners use cookies.", true, tc.controls...)}}
		m, ctx := styleOpen(t, d, tc.page)
		report, err := MeasureStyle(ctx, m, "ws", "run")
		if err != nil {
			t.Fatal(name, err)
		}
		if report.Consent != consentHidden || len(d.pressed) != 0 || !slices.Equal(d.hides, []int{1, 0}) || d.layers[0].hidden {
			t.Fatalf("%s: consent %q pressed %v hides %v", name, report.Consent, d.pressed, d.hides)
		}
	}
}

func TestStyleReportsAWall(t *testing.T) {
	frame := &styleLayer{fact: map[string]any{"element": "div.cmp", "box": sweepBox(0, 0, 1280, 800), "frame": true, "centre": true}}
	modal := &styleLayer{fact: map[string]any{"element": "div.paywall", "box": sweepBox(340, 200, 600, 400), "modal": true, "centre": true,
		"text": "Subscribe to keep reading"}}
	header := &styleLayer{fact: map[string]any{"element": "header.top", "box": sweepBox(0, 0, 1280, 64), "text": "Menu Shop About"}}
	for name, tc := range map[string]struct {
		page   OpenRequest
		layers []*styleLayer
		want   string
	}{
		"frame over the page": {styleFresh, []*styleLayer{styleBanner("Cookies", false, styleButton("OK")), frame}, consentWall},
		"modal":               {styleDevPage, []*styleLayer{modal}, consentWall},
		"sticky header":       {styleFresh, []*styleLayer{header}, consentNone},
	} {
		d := &styleDriver{layers: tc.layers}
		m, ctx := styleOpen(t, d, tc.page)
		report, err := MeasureStyle(ctx, m, "ws", "run")
		if err != nil || report.Consent != tc.want || len(d.pressed) != 0 {
			t.Fatalf("%s: consent %q pressed %v: %v", name, report.Consent, d.pressed, err)
		}
	}
}

func TestStyleNeverPressesAnythingButAClearDecline(t *testing.T) {
	for _, name := range []string{"Reject all", "Reject cookies", "Decline", "Alle ablehnen", "Tout refuser", "모두 거부", "すべて拒否", "Only necessary"} {
		if consentDeclineControl(consentLayer{Controls: []consentControl{{Name: "Accept all"}, {Name: name}}}) != 1 {
			t.Fatalf("%q is a decline", name)
		}
	}
	for _, name := range []string{"Accept all", "OK", "Got it", "Agree and close", "Allow all", "Accept or reject", "Manage settings",
		"모두 동의", "同意する", "Reject all and accept necessary"} {
		if i := consentDeclineControl(consentLayer{Controls: []consentControl{{Name: name}, {Name: name, Link: true}}}); i != -1 {
			t.Fatalf("%q pressed as a decline", name)
		}
	}
}

func styleTextFact(family string, size float64, weight int, line, tracking string, chars int, extra map[string]any) map[string]any {
	fact := map[string]any{"family": family, "size": size, "weight": weight, "line": line, "tracking": tracking,
		"transform": "none", "chars": chars, "color": [4]float64{17, 17, 17, 1}}
	for k, v := range extra {
		fact[k] = v
	}
	return fact
}

func TestStyleGroupsTypeByUseAndColoursByShare(t *testing.T) {
	const inter, display, mono = "Inter, sans-serif", `"Inter Display", sans-serif`, `"JetBrains Mono", monospace`
	facts := map[string]any{
		"faces": []string{"Inter"},
		"texts": []any{
			styleTextFact(display, 56, 700, "61.6px", "-1.12px", 20, map[string]any{"heading": true}),
			styleTextFact(inter, 24, 600, "32px", "normal", 30, map[string]any{"heading": true}),
			styleTextFact(inter, 16, 400, "24px", "normal", 300, nil),
			styleTextFact(inter, 16, 400, "24px", "normal", 200, nil),
			styleTextFact(inter, 12, 400, "normal", "normal", 40, nil),
			styleTextFact(inter, 14, 500, "20px", "0.7px", 30, map[string]any{"control": true, "transform": "uppercase", "color": [4]float64{37, 99, 235, 1}}),
			styleTextFact(mono, 14, 400, "20px", "normal", 60, nil),
		},
		"counts": map[string]map[string]int{
			"backgrounds": {"255,255,255,1": 10, "37,99,235,1": 3, "0,0,0,0.5": 1},
			"spacing":     {"8": 10, "16": 6, "24": 4, "12": 1, "1": 5},
			"radii":       {"8px": 5, "9999px": 2},
			"shadows":     {"rgba(0, 0, 0, 0.1) 0px 1px 2px 0px": 3},
			"durations":   {"0.2s": 4},
			"easings":     {"ease-out": 4},
			"borders":     {"1px solid rgb(229, 231, 235)": 7},
		},
	}
	paint := styleFill(128, 100, color.NRGBA{255, 255, 255, 255})
	for y := 70; y < 100; y++ {
		for x := range 128 {
			c := color.NRGBA{37, 99, 235, 255}
			if y >= 90 {
				c = color.NRGBA{0, uint8(128 + x/2), 0, 255}
			}
			paint.SetNRGBA(x, y, c)
		}
	}
	d := &styleDriver{sweepDriver: &sweepDriver{paint: map[int]*image.NRGBA{390: paint}}, style: map[int]any{390: facts, 1440: facts}}
	m, ctx := styleOpen(t, d, styleFresh)
	report, err := MeasureStyle(ctx, m, "ws", "run")
	if err != nil {
		t.Fatal(err)
	}
	phone := report.Views[0]
	want := map[string]StyleType{
		"display": {Family: "Inter Display", Size: 56, Weight: 700, LineHeight: 1.1, Tracking: -0.02, Chars: 20},
		"heading": {Family: "Inter", Size: 24, Weight: 600, LineHeight: 1.33, Chars: 30},
		"body":    {Family: "Inter", Size: 16, Weight: 400, LineHeight: 1.5, Chars: 500},
		"small":   {Family: "Inter", Size: 12, Weight: 400, Chars: 40},
		"ui":      {Family: "Inter", Size: 14, Weight: 500, LineHeight: 1.43, Tracking: 0.05, Transform: "uppercase", Chars: 30},
		"code":    {Family: "JetBrains Mono", Size: 14, Weight: 400, LineHeight: 1.43, Chars: 60},
	}
	for use, style := range want {
		if got := phone.Types[use]; got.Total != 1 || len(got.Items) != 1 || got.Items[0] != style {
			t.Fatalf("%s: %+v", use, got)
		}
	}
	if len(phone.Types) != len(want) || phone.Texts != 7 {
		t.Fatalf("uses %v, texts %d", phone.Types, phone.Texts)
	}
	colors := phone.Colors.Items
	if phone.Colors.Total != 4 || len(colors) != 4 ||
		colors[0] != (StyleColor{Value: "#ffffff", Backgrounds: 10, Share: 0.7}) ||
		colors[1] != (StyleColor{Value: "#2563eb", TextChars: 30, Backgrounds: 3, Share: 0.2}) ||
		colors[2] != (StyleColor{Value: "#111111", TextChars: 650}) || colors[3] != (StyleColor{Value: "#00000080", Backgrounds: 1}) ||
		phone.Imagery != 0.1 {
		t.Fatalf("colours %+v imagery %v", phone.Colors, phone.Imagery)
	}
	if phone.SpacingStep != 8 || phone.Spacing.Items[0] != (StyleValue{"8", 10}) || phone.Radii.Items[0] != (StyleValue{"8px", 5}) ||
		phone.Shadows.Total != 1 || phone.Borders.Items[0].Count != 7 || phone.Durations.Items[0] != (StyleValue{"0.2s", 4}) ||
		phone.Easings.Items[0] != (StyleValue{"ease-out", 4}) {
		t.Fatalf("values %+v", phone)
	}
	fonts := report.Fonts.Items
	if report.Fonts.Total != 3 || fonts[0] != (StyleFont{Family: "Inter", Stack: inter, Chars: 600, Share: 0.882, Loaded: true}) ||
		fonts[1].Family != "JetBrains Mono" || fonts[1].Loaded || fonts[2].Family != "Inter Display" || fonts[2].Loaded {
		t.Fatalf("fonts %+v", report.Fonts)
	}
}

func TestStyleSpacingStepNeedsMostValuesOnIt(t *testing.T) {
	for want, counts := range map[int]map[string]int{
		8: {"8": 4, "16": 4, "12": 2, "2": 9},
		4: {"4": 4, "12": 4, "6": 1},
		0: {"5": 3, "13": 3, "8": 1},
	} {
		if got := styleStep(counts); got != want {
			t.Fatalf("%v: step %d, want %d", counts, got, want)
		}
	}
}

func TestStyleBoundsEveryListWithTotals(t *testing.T) {
	shadows, radii := map[string]int{}, map[string]int{}
	var texts []any
	for i := range 30 {
		shadows[fmt.Sprintf("rgba(0, 0, 0, 0.1) 0px %dpx 2px 0px", i)] = i + 1
		radii[fmt.Sprintf("%dpx", i)] = 1
		texts = append(texts, styleTextFact("Inter", float64(10+i), 400, "normal", "normal", 10, map[string]any{"color": [4]float64{float64(i), 0, 0, 1}}))
	}
	facts := map[string]any{"texts": texts, "counts": map[string]map[string]int{"shadows": shadows, "radii": radii}}
	d := &styleDriver{style: map[int]any{390: facts}}
	m, ctx := styleOpen(t, d, styleFresh)
	report, err := MeasureStyle(ctx, m, "ws", "run")
	if err != nil {
		t.Fatal(err)
	}
	phone := report.Views[0]
	if len(phone.Shadows.Items) != styleTop || phone.Shadows.Total != 30 || phone.Shadows.Items[0].Count != 30 ||
		len(phone.Radii.Items) != styleTop || phone.Radii.Total != 30 ||
		len(phone.Colors.Items) != styleTop || phone.Colors.Total != 30 {
		t.Fatalf("shadows %d/%d radii %d/%d colours %d/%d", len(phone.Shadows.Items), phone.Shadows.Total,
			len(phone.Radii.Items), phone.Radii.Total, len(phone.Colors.Items), phone.Colors.Total)
	}
	for use, list := range phone.Types {
		if len(list.Items) > stylePerUse {
			t.Fatalf("%s keeps %d", use, len(list.Items))
		}
	}
	if body := phone.Types["body"]; len(body.Items) != stylePerUse || body.Total != 26 {
		t.Fatalf("body %d of %d", len(body.Items), body.Total)
	}
}

func TestStyleMeasuresDarkOnlyWhenThePageHasIt(t *testing.T) {
	for _, dark := range []bool{false, true} {
		d := &styleDriver{sweepDriver: &sweepDriver{darkLook: dark}}
		m, ctx := styleOpen(t, d, OpenRequest{URL: "https://reference.test/", Size: "desktop", Theme: "light"})
		opened := len(d.widths)
		report, err := MeasureStyle(ctx, m, "ws", "run")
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
		measured := d.widths[opened:]
		if report.Dark != dark || !slices.Equal(views, want) || measured[len(measured)-1] != 1280 || d.themes[len(d.themes)-1] != "light" {
			t.Fatalf("dark look %t: dark %t views %v widths %v themes %v", dark, report.Dark, views, measured, d.themes)
		}
	}
}

func TestStyleMeasuresAPublicPageTheSweepsRefuse(t *testing.T) {
	d := &styleDriver{}
	m, ctx := styleOpen(t, d, styleFresh)
	for _, sweep := range []func(context.Context, *Manager, string, string) (SweepReport, error){LayoutSweep, ContrastSweep} {
		if report, err := sweep(ctx, m, "ws", "run"); err == nil || len(report.Views) != 0 {
			t.Fatalf("%s swept a public page: %+v", report.Check, report)
		}
	}
	if report, err := MeasureStyle(ctx, m, "ws", "run"); err != nil || len(report.Views) != 2 || report.Consent != consentNone {
		t.Fatalf("style %+v: %v", report, err)
	}
}
