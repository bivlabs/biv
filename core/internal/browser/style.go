package browser

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

const (
	styleTexts      = 3000
	styleTop        = 12
	stylePerUse     = 4
	styleShareWidth = 64
	styleNear       = 24.0
	styleSpacingMin = 4.0
)

var styleUses = []string{"display", "heading", "body", "small", "ui", "code"}

type StyleList[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
}

func styleCap[T any](items []T, keep int) StyleList[T] {
	return StyleList[T]{Items: items[:min(len(items), keep)], Total: len(items)}
}

type StyleValue struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

type StyleFont struct {
	Family string  `json:"family"`
	Stack  string  `json:"stack"`
	Chars  int     `json:"chars"`
	Share  float64 `json:"share"`
	Loaded bool    `json:"loaded"`
}

type StyleType struct {
	Family     string  `json:"family"`
	Size       float64 `json:"size"`
	Weight     int     `json:"weight"`
	LineHeight float64 `json:"line_height,omitempty"`
	Tracking   float64 `json:"tracking_em,omitempty"`
	Transform  string  `json:"transform,omitempty"`
	Chars      int     `json:"chars"`
}

type StyleColor struct {
	Value       string  `json:"value"`
	TextChars   int     `json:"text_chars,omitempty"`
	Backgrounds int     `json:"backgrounds,omitempty"`
	Share       float64 `json:"share"`
}

type StyleView struct {
	Width       int                             `json:"width"`
	Theme       string                          `json:"theme"`
	Texts       int                             `json:"texts"`
	Truncated   bool                            `json:"truncated,omitempty"`
	Types       map[string]StyleList[StyleType] `json:"types"`
	Colors      StyleList[StyleColor]           `json:"colors"`
	Imagery     float64                         `json:"imagery"`
	Borders     StyleList[StyleValue]           `json:"borders"`
	Radii       StyleList[StyleValue]           `json:"radii"`
	Shadows     StyleList[StyleValue]           `json:"shadows"`
	Spacing     StyleList[StyleValue]           `json:"spacing"`
	SpacingStep int                             `json:"spacing_step"`
	Durations   StyleList[StyleValue]           `json:"durations"`
	Easings     StyleList[StyleValue]           `json:"easings"`
}

type StyleReport struct {
	URL     string               `json:"url"`
	View    View                 `json:"view"`
	Dark    bool                 `json:"dark"`
	Consent string               `json:"consent"`
	Fonts   StyleList[StyleFont] `json:"fonts"`
	Views   []StyleView          `json:"views"`
}

func (r StyleReport) Texts() int {
	n := 0
	for _, v := range r.Views {
		n += v.Texts
	}
	return n
}

func (r StyleReport) Totals() map[string]int {
	totals := map[string]int{"fonts": r.Fonts.Total}
	for _, v := range r.Views {
		totals["colors"] += v.Colors.Total
		for _, t := range v.Types {
			totals["types"] += t.Total
		}
	}
	return totals
}

func MeasureStyle(ctx context.Context, m *Manager, workspace, runID string) (report StyleReport, err error) {
	err = m.action(ctx, workspace, runID, func(ctx context.Context, p *Page) (err error) {
		own := p.view
		report.View = own
		defer func() { err = errors.Join(err, p.applyView(ctx, own)) }()
		defer func() { err = errors.Join(err, p.callOn(ctx, consentHide, map[string]any{}, nil, nil)) }()
		if report.Consent, err = consentClear(ctx, p); err != nil {
			return err
		}
		if report.Dark, err = sweepHasDark(ctx, p, own); err != nil {
			return err
		}
		themes := []string{"light"}
		if report.Dark {
			themes = append(themes, "dark")
		}
		for _, theme := range themes {
			for _, view := range sweepWidths {
				view.Theme = theme
				if err := p.applyView(ctx, view); err != nil {
					return err
				}
				facts, err := styleRead(ctx, p)
				if err != nil {
					return err
				}
				measured, err := styleMeasure(ctx, p, facts)
				if err != nil {
					return err
				}
				measured.Width, measured.Theme = view.Width, theme
				if len(report.Views) == 0 {
					report.Fonts = styleFonts(facts)
				}
				report.Views = append(report.Views, measured)
			}
		}
		where, err := p.location(ctx)
		report.URL = where.URL
		return err
	})
	return report, err
}

type styleFacts struct {
	Truncated bool                      `json:"truncated"`
	Faces     []string                  `json:"faces"`
	Texts     []styleText               `json:"texts"`
	Counts    map[string]map[string]int `json:"counts"`
}

type styleText struct {
	Chars     int       `json:"chars"`
	Family    string    `json:"family"`
	Size      float64   `json:"size"`
	Weight    int       `json:"weight"`
	Line      string    `json:"line"`
	Tracking  string    `json:"tracking"`
	Transform string    `json:"transform"`
	Color     sweepRGBA `json:"color"`
	Heading   bool      `json:"heading"`
	Control   bool      `json:"control"`
	Code      bool      `json:"code"`
}

func styleRead(ctx context.Context, p *Page) (styleFacts, error) {
	var facts styleFacts
	err := p.callOn(ctx, styleFactsScript, map[string]any{"texts": styleTexts}, nil, &facts)
	return facts, err
}

func styleMeasure(ctx context.Context, p *Page, facts styleFacts) (StyleView, error) {
	v := StyleView{Texts: len(facts.Texts), Truncated: facts.Truncated, Types: styleTypes(facts.Texts)}
	for name, list := range map[string]*StyleList[StyleValue]{"borders": &v.Borders, "radii": &v.Radii, "shadows": &v.Shadows,
		"spacing": &v.Spacing, "durations": &v.Durations, "easings": &v.Easings} {
		*list = styleCap(styleValues(facts.Counts[name]), styleTop)
	}
	v.SpacingStep = styleStep(facts.Counts["spacing"])
	data, err := p.capture(ctx, map[string]any{"format": "png"})
	if err != nil {
		return v, err
	}
	shot, err := decodeNRGBA(data)
	if err != nil {
		return v, err
	}
	w, h := shot.Rect.Dx(), shot.Rect.Dy()
	if w > styleShareWidth {
		shot = shrink(shot, styleShareWidth, max(1, h*styleShareWidth/w))
	}
	colors, imagery := styleColors(facts, shot.Pix)
	v.Colors, v.Imagery = styleCap(colors, styleTop), imagery
	return v, nil
}

func styleValues(counts map[string]int) []StyleValue {
	var out []StyleValue
	for value, n := range counts {
		out = append(out, StyleValue{Value: value, Count: n})
	}
	slices.SortFunc(out, func(a, b StyleValue) int { return cmp.Or(b.Count-a.Count, strings.Compare(a.Value, b.Value)) })
	return out
}

func styleStep(counts map[string]int) int {
	for _, step := range []float64{8, 4} {
		on, all := 0, 0
		for value, n := range counts {
			px, err := strconv.ParseFloat(value, 64)
			if err != nil || px < styleSpacingMin {
				continue
			}
			all += n
			if math.Abs(px-step*math.Round(px/step)) < 0.05 {
				on += n
			}
		}
		if all > 0 && on*5 >= all*4 {
			return int(step)
		}
	}
	return 0
}

func styleUse(t styleText) string {
	switch {
	case t.Code || strings.Contains(strings.ToLower(t.Family), "monospace"):
		return "code"
	case t.Control:
		return "ui"
	case t.Size >= 40:
		return "display"
	case t.Heading:
		return "heading"
	case t.Size < 14:
		return "small"
	}
	return "body"
}

func styleFamily(stack string) string {
	first, _, _ := strings.Cut(stack, ",")
	return strings.Trim(strings.TrimSpace(first), `"'`)
}

func styleTypes(texts []styleText) map[string]StyleList[StyleType] {
	groups := map[string]map[StyleType]int{}
	for _, t := range texts {
		key := StyleType{Family: styleFamily(t.Family), Size: t.Size, Weight: t.Weight, Transform: t.Transform}
		if key.Transform == "none" {
			key.Transform = ""
		}
		if px, err := strconv.ParseFloat(strings.TrimSuffix(t.Line, "px"), 64); err == nil && t.Size > 0 {
			key.LineHeight = math.Round(px/t.Size*100) / 100
		}
		if px, err := strconv.ParseFloat(strings.TrimSuffix(t.Tracking, "px"), 64); err == nil && t.Size > 0 {
			key.Tracking = math.Round(px/t.Size*1000) / 1000
		}
		use := styleUse(t)
		if groups[use] == nil {
			groups[use] = map[StyleType]int{}
		}
		groups[use][key] += t.Chars
	}
	out := map[string]StyleList[StyleType]{}
	for _, use := range styleUses {
		var types []StyleType
		for key, chars := range groups[use] {
			key.Chars = chars
			types = append(types, key)
		}
		slices.SortFunc(types, func(a, b StyleType) int {
			return cmp.Or(b.Chars-a.Chars, cmp.Compare(b.Size, a.Size), b.Weight-a.Weight, strings.Compare(a.Family, b.Family))
		})
		if len(types) > 0 {
			out[use] = styleCap(types, stylePerUse)
		}
	}
	return out
}

func styleFonts(facts styleFacts) StyleList[StyleFont] {
	chars, total := map[string]int{}, 0
	for _, t := range facts.Texts {
		chars[t.Family] += t.Chars
		total += t.Chars
	}
	loaded := map[string]bool{}
	for _, face := range facts.Faces {
		loaded[strings.ToLower(face)] = true
	}
	var fonts []StyleFont
	for stack, n := range chars {
		family := styleFamily(stack)
		fonts = append(fonts, StyleFont{Family: family, Stack: stack, Chars: n,
			Share: math.Round(float64(n)/float64(total)*1000) / 1000, Loaded: loaded[strings.ToLower(family)]})
	}
	slices.SortFunc(fonts, func(a, b StyleFont) int { return cmp.Or(b.Chars-a.Chars, strings.Compare(a.Stack, b.Stack)) })
	return styleCap(fonts, styleTop)
}

func styleHex(c sweepRGBA) string {
	hex := fmt.Sprintf("#%02x%02x%02x", int(math.Round(c[0])), int(math.Round(c[1])), int(math.Round(c[2])))
	if c[3] < 1 {
		hex += fmt.Sprintf("%02x", int(math.Round(c[3]*255)))
	}
	return hex
}

func styleColors(facts styleFacts, pix []uint8) ([]StyleColor, float64) {
	byHex := map[string]*StyleColor{}
	rgb := map[string]sweepRGBA{}
	entry := func(c sweepRGBA) *StyleColor {
		hex := styleHex(c)
		if byHex[hex] == nil {
			byHex[hex], rgb[hex] = &StyleColor{Value: hex}, c
		}
		return byHex[hex]
	}
	for _, t := range facts.Texts {
		if t.Color[3] > 0 {
			entry(t.Color).TextChars += t.Chars
		}
	}
	for raw, n := range facts.Counts["backgrounds"] {
		var c sweepRGBA
		if _, err := fmt.Sscanf(raw, "%g,%g,%g,%g", &c[0], &c[1], &c[2], &c[3]); err == nil && c[3] > 0 {
			entry(c).Backgrounds += n
		}
	}
	var opaque []string
	for hex, c := range rgb {
		if c[3] >= 1 {
			opaque = append(opaque, hex)
		}
	}
	slices.Sort(opaque)
	counts, pixels, imagery := map[string]int{}, len(pix)/4, 0
	for i := 0; i+3 < len(pix); i += 4 {
		best, near := "", styleNear
		for _, hex := range opaque {
			c := rgb[hex]
			if d := math.Sqrt(sq(float64(pix[i])-c[0]) + sq(float64(pix[i+1])-c[1]) + sq(float64(pix[i+2])-c[2])); d <= near {
				best, near = hex, d
			}
		}
		if best == "" {
			imagery++
		} else {
			counts[best]++
		}
	}
	share := func(n int) float64 {
		if pixels == 0 {
			return 0
		}
		return math.Round(float64(n)/float64(pixels)*1000) / 1000
	}
	var out []StyleColor
	for hex, c := range byHex {
		c.Share = share(counts[hex])
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b StyleColor) int {
		return cmp.Or(cmp.Compare(b.Share, a.Share), (b.TextChars+b.Backgrounds)-(a.TextChars+a.Backgrounds), strings.Compare(a.Value, b.Value))
	})
	return out, share(imagery)
}

func sq(v float64) float64 { return v * v }

const styleFactsScript = `function(options) {
const limit = 5000;
` + jsColor + `const all = document.body ? Array.from(document.body.querySelectorAll("*")) : [];
const out = {truncated: all.length > limit, faces: [], texts: [], counts: {borders: {}, radii: {}, shadows: {}, spacing: {}, durations: {}, easings: {}, backgrounds: {}}};
const count = (name, key) => { out.counts[name][key] = (out.counts[name][key] || 0) + 1; };
for (const f of document.fonts) if (f.status === "loaded" && out.faces.length < 50) out.faces.push(f.family.replace(/^["']|["']$/g, ""));
for (const e of all.slice(0, limit)) {
  if (["SCRIPT", "STYLE", "NOSCRIPT", "TEMPLATE", "TITLE", "OPTION"].includes(e.tagName) || e.closest("[data-biv-core-hidden]")) continue;
  const s = getComputedStyle(e), r = e.getBoundingClientRect();
  if (s.display === "none" || s.visibility !== "visible" || parseFloat(s.opacity) === 0 || r.width < 1 || r.height < 1) continue;
  const side = ["Top", "Right", "Bottom", "Left"].find(k => parseFloat(s["border" + k + "Width"]) > 0 && s["border" + k + "Style"] !== "none");
  if (side) count("borders", s["border" + side + "Width"] + " " + s["border" + side + "Style"] + " " + s["border" + side + "Color"]);
  if (s.borderRadius && !/^0px( 0px)*$/.test(s.borderRadius)) count("radii", s.borderRadius);
  if (s.boxShadow && s.boxShadow !== "none") count("shadows", s.boxShadow);
  for (const k of ["paddingTop", "paddingRight", "paddingBottom", "paddingLeft", "marginTop", "marginRight", "marginBottom", "marginLeft", "rowGap", "columnGap"]) {
    const v = parseFloat(s[k]);
    if (v > 0) count("spacing", String(Math.round(v * 10) / 10));
  }
  for (const [d, f] of [[s.transitionDuration, s.transitionTimingFunction], [s.animationDuration, s.animationTimingFunction]]) {
    const durations = (d || "").split(","), i = durations.findIndex(x => parseFloat(x) > 0);
    if (i < 0) continue;
    count("durations", durations[i].trim());
    const easings = (f || "ease").split(/,(?![^(]*\))/);
    count("easings", (easings[i] || easings[0]).trim());
  }
  const bg = parse(s.backgroundColor);
  if (bg[3] > 0) count("backgrounds", bg.join(","));
  const own = Array.from(e.childNodes).filter(n => n.nodeType === 3 && n.textContent.trim());
  if (!own.length) continue;
  if (out.texts.length >= options.texts) { out.truncated = true; continue; }
  const text = own.map(n => n.textContent).join(" ").replace(/\s+/g, " ").trim();
  out.texts.push({chars: text.length, family: s.fontFamily, size: parseFloat(s.fontSize), weight: parseInt(s.fontWeight, 10) || 400,
    line: s.lineHeight, tracking: s.letterSpacing, transform: s.textTransform, color: parse(s.color),
    heading: !!e.closest("h1,h2,h3,h4,h5,h6,[role=heading]"),
    control: !!e.closest("button,input,select,textarea,label,summary,[role=button],[role=tab],[role=menuitem],nav a"),
    code: !!e.closest("code,pre,kbd,samp")});
}
return out;
}`
