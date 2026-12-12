package browser

import (
	"context"
	"errors"
	"image"
	"math"
	"slices"
)

const (
	sweepSpeckShare = 0.05
	sweepSamples    = 4096
)

type sweepRGBA = [4]float64

var sweepWhite = sweepRGBA{255, 255, 255, 1}

type sweepText struct {
	Element    string    `json:"element"`
	Text       string    `json:"text"`
	Size       float64   `json:"size"`
	Bold       bool      `json:"bold"`
	Color      sweepRGBA `json:"color"`
	Opacity    float64   `json:"opacity"`
	Background sweepRGBA `json:"background"`
	Image      bool      `json:"image"`
	Box        Rect      `json:"box"`
	Rects      []Rect    `json:"rects"`
}

func sweepContrast(ctx context.Context, p *Page, view View) (SweepView, error) {
	var facts struct {
		Checked   int         `json:"checked"`
		Truncated bool        `json:"truncated"`
		Texts     []sweepText `json:"texts"`
	}
	v := SweepView{}
	if err := p.callOn(ctx, sweepTextsScript, nil, nil, &facts); err != nil {
		return v, err
	}
	v.Checked, v.Truncated = facts.Checked, facts.Truncated
	painted, scale, err := sweepPaint(ctx, p, view, &v)
	if err != nil {
		return v, err
	}
	for _, t := range facts.Texts {
		required := 4.5
		if t.Size >= 24 || t.Size >= 18.66 && t.Bold {
			required = 3
		}
		fg := t.Color
		fg[3] *= t.Opacity
		finding := SweepFinding{Element: t.Element, Text: t.Text, Box: t.Box, Limit: required, Detail: "measured on the painted background"}
		ratio, ok := sweepPaintedRatio(painted, scale, t.Rects, fg)
		if !ok {
			if t.Image {
				finding.Kind, finding.Detail = "undetermined", "text over a background image or gradient the capture did not reach"
				v.add(finding)
				continue
			}
			ratio, finding.Detail = sweepRatio(sweepOver(fg, t.Background), t.Background), "from the computed background colours"
		}
		if finding.Value = math.Round(ratio*100) / 100; finding.Value < required {
			finding.Kind = "low_contrast"
			v.add(finding)
		}
	}
	return v, nil
}

func sweepPaint(ctx context.Context, p *Page, view View, v *SweepView) (img *image.NRGBA, scale float64, err error) {
	if err := p.callOn(ctx, sweepHide, true, nil, nil); err != nil {
		v.PaintError = err.Error()
		return nil, 0, nil
	}
	defer func() { err = errors.Join(err, p.callOn(ctx, sweepHide, false, nil, nil)) }()
	metrics, err := p.metrics(ctx)
	if err != nil {
		return nil, 0, err
	}
	clip := Rect{Width: math.Ceil(metrics.Content.Width), Height: math.Ceil(metrics.Content.Height)}
	if clip.Width < 1 || clip.Height < 1 {
		return nil, 0, nil
	}
	clip, cut, err := fit(clip, 1)
	if err != nil {
		return nil, 0, err
	}
	data, err := p.capture(ctx, map[string]any{"format": "png", "captureBeyondViewport": true,
		"clip": map[string]any{"x": 0, "y": 0, "width": clip.Width, "height": clip.Height, "scale": 1 / view.Scale}})
	if err != nil {
		return nil, 0, err
	}
	if img, err = decodeNRGBA(data); err != nil {
		return nil, 0, err
	}
	v.Painted, v.Truncated = true, v.Truncated || cut
	return img, float64(img.Rect.Dx()) / clip.Width, nil
}

func sweepPaintedRatio(img *image.NRGBA, scale float64, rects []Rect, fg sweepRGBA) (float64, bool) {
	if img == nil || len(rects) == 0 {
		return 0, false
	}
	w, h := float64(img.Rect.Dx()), float64(img.Rect.Dy())
	area := 0.0
	for _, r := range rects {
		if r.X < 0 || r.Y < 0 || (r.X+r.Width)*scale > w+0.5 || (r.Y+r.Height)*scale > h+0.5 {
			return 0, false
		}
		area += r.Width * r.Height * scale * scale
	}
	step := max(1, int(math.Sqrt(area/sweepSamples)))
	var ratios []float64
	for _, r := range rects {
		x1, y1 := min(int(w), int(math.Ceil((r.X+r.Width)*scale))), min(int(h), int(math.Ceil((r.Y+r.Height)*scale)))
		for y := int(r.Y * scale); y < y1; y += step {
			for x := int(r.X * scale); x < x1; x += step {
				px := img.Pix[y*img.Stride+x*4:]
				bg := sweepOver(sweepRGBA{float64(px[0]), float64(px[1]), float64(px[2]), float64(px[3]) / 255}, sweepWhite)
				ratios = append(ratios, sweepRatio(sweepOver(fg, bg), bg))
			}
		}
	}
	if len(ratios) == 0 {
		return 0, false
	}
	slices.Sort(ratios)
	return ratios[int(float64(len(ratios))*sweepSpeckShare)], true
}

func sweepOver(top, under sweepRGBA) sweepRGBA {
	a := top[3]
	return sweepRGBA{top[0]*a + under[0]*(1-a), top[1]*a + under[1]*(1-a), top[2]*a + under[2]*(1-a), 1}
}

func sweepRatio(a, b sweepRGBA) float64 {
	luminance := func(c sweepRGBA) float64 {
		channel := func(v float64) float64 {
			v /= 255
			if v <= 0.04045 {
				return v / 12.92
			}
			return math.Pow((v+0.055)/1.055, 2.4)
		}
		return 0.2126*channel(c[0]) + 0.7152*channel(c[1]) + 0.0722*channel(c[2])
	}
	l1, l2 := luminance(a), luminance(b)
	return (math.Max(l1, l2) + 0.05) / (math.Min(l1, l2) + 0.05)
}

const sweepHide = `function(on) {
const mark = "--biv-core-sweep";
document.adoptedStyleSheets = document.adoptedStyleSheets.filter(s => !(s.cssRules.length && s.cssRules[0].cssText.includes(mark)));
if (on) {
  const sheet = new CSSStyleSheet();
  sheet.replaceSync("*, *::before, *::after, *::marker { " + mark + ": 1; color: transparent !important; -webkit-text-fill-color: transparent !important; caret-color: transparent !important; text-decoration-color: transparent !important; }");
  document.adoptedStyleSheets = [...document.adoptedStyleSheets, sheet];
}
return true;
}`

const jsColor = `const canvas = document.createElement("canvas");
canvas.width = canvas.height = 1;
const g = canvas.getContext("2d", {willReadFrequently: true});
const parse = c => {
  const m = /^rgba?\(\s*([\d.]+)[\s,]+([\d.]+)[\s,]+([\d.]+)(?:\s*[,\/]\s*([\d.]+)(%?))?\s*\)$/.exec(c);
  if (m) return [+m[1], +m[2], +m[3], m[4] === undefined ? 1 : m[5] ? m[4] / 100 : +m[4]];
  g.clearRect(0, 0, 1, 1); g.fillStyle = "#000"; g.fillStyle = c; g.fillRect(0, 0, 1, 1);
  const d = g.getImageData(0, 0, 1, 1).data;
  return [d[0], d[1], d[2], d[3] / 255];
};
`

const sweepTextsScript = `function() {
` + jsLabel + `
const limit = 5000;
` + jsColor + `const over = (top, under) => { const a = top[3]; return [0, 1, 2].map(i => top[i] * a + under[i] * (1 - a)).concat(1); };
const box = r => ({x: r.left + scrollX, y: r.top + scrollY, width: r.width, height: r.height});
const behind = e => {
  const layers = [];
  let opacity = 1, image = false, done = false;
  for (let a = e; a; a = a.parentElement) {
    const s = getComputedStyle(a);
    opacity *= parseFloat(s.opacity);
    if (done) continue;
    if (s.backgroundImage !== "none") { image = done = true; continue; }
    const c = parse(s.backgroundColor);
    if (c[3] > 0) layers.push(c);
    done = c[3] >= 1;
  }
  let base = [255, 255, 255, 1];
  for (let i = layers.length - 1; i >= 0; i--) base = over(layers[i], base);
  return {background: base, opacity, image};
};
let all = document.body ? Array.from(document.body.querySelectorAll("*")) : [];
const out = {checked: 0, truncated: all.length > limit, texts: []};
for (const e of all.slice(0, limit)) {
  if (["SCRIPT", "STYLE", "NOSCRIPT", "TEMPLATE", "TITLE", "OPTION"].includes(e.tagName)) continue;
  const own = Array.from(e.childNodes).filter(n => n.nodeType === 3 && n.textContent.trim());
  if (!own.length) continue;
  const s = getComputedStyle(e), r = e.getBoundingClientRect();
  if (s.display === "none" || s.visibility !== "visible" || r.width <= 1 || r.height <= 1 || e.closest(":disabled")) continue;
  out.checked++;
  const rects = [];
  for (const n of own) {
    const range = document.createRange();
    range.selectNodeContents(n);
    for (const q of range.getClientRects()) if (rects.length < 20 && q.width > 0 && q.height > 0) rects.push(box(q));
  }
  out.texts.push({element: label(e), text: own.map(n => n.textContent.trim()).join(" ").replace(/\s+/g, " ").slice(0, 60),
    size: parseFloat(s.fontSize), bold: parseInt(s.fontWeight, 10) >= 700, color: parse(s.color), ...behind(e), box: box(r), rects});
}
return out;
}`
