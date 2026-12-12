package browser

import (
	"context"
	"errors"
	"math"
	"slices"
	"unicode"
)

const (
	sweepPerKind     = 20
	sweepTargetsMax  = 1000
	sweepTinyText    = 12.0
	sweepTinyCJK     = 13.0
	sweepPhoneTarget = 44.0
	sweepWideTarget  = 24.0
)

var sweepWidths = []View{Sizes["mobile"], {Size: "wide", Width: 1440, Height: 900, Scale: 1}}

type SweepFinding struct {
	Kind    string  `json:"kind"`
	Element string  `json:"element"`
	Text    string  `json:"text,omitempty"`
	Box     Rect    `json:"box"`
	Value   float64 `json:"value"`
	Limit   float64 `json:"limit"`
	Detail  string  `json:"detail,omitempty"`
}

type SweepView struct {
	Width      int            `json:"width"`
	Theme      string         `json:"theme"`
	Checked    int            `json:"checked"`
	Findings   []SweepFinding `json:"findings"`
	Totals     map[string]int `json:"totals"`
	Painted    bool           `json:"painted,omitempty"`
	PaintError string         `json:"paint_error,omitempty"`
	Truncated  bool           `json:"truncated,omitempty"`
}

type SweepReport struct {
	Check  string         `json:"check"`
	URL    string         `json:"url"`
	View   View           `json:"view"`
	Dark   bool           `json:"dark"`
	Views  []SweepView    `json:"views"`
	Totals map[string]int `json:"totals"`
	Pass   bool           `json:"pass"`
}

func (r SweepReport) Checked() int {
	n := 0
	for _, v := range r.Views {
		n += v.Checked
	}
	return n
}

func (v *SweepView) add(f SweepFinding) {
	if v.Totals == nil {
		v.Totals = map[string]int{}
	}
	v.Totals[f.Kind]++
	if v.Totals[f.Kind] <= sweepPerKind {
		v.Findings = append(v.Findings, f)
	}
}

func LayoutSweep(ctx context.Context, m *Manager, workspace, runID string) (SweepReport, error) {
	return sweepPage(ctx, m, workspace, runID, "layout", sweepLayout)
}

func ContrastSweep(ctx context.Context, m *Manager, workspace, runID string) (SweepReport, error) {
	return sweepPage(ctx, m, workspace, runID, "contrast", sweepContrast)
}

func sweepPage(ctx context.Context, m *Manager, workspace, runID, check string, measure func(context.Context, *Page, View) (SweepView, error)) (report SweepReport, err error) {
	report.Check, report.Totals = check, map[string]int{}
	err = m.action(ctx, workspace, runID, func(ctx context.Context, p *Page) (err error) {
		if p.mode == "fresh" {
			return errors.New("visual checks read workspace pages: a dev server or a local file")
		}
		own := p.view
		report.View = own
		defer func() { err = errors.Join(err, p.applyView(ctx, own)) }()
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
				measured, err := measure(ctx, p, view)
				if err != nil {
					return err
				}
				measured.Width, measured.Theme = view.Width, theme
				if measured.Totals == nil {
					measured.Totals = map[string]int{}
				}
				for kind, n := range measured.Totals {
					report.Totals[kind] += n
				}
				report.Views = append(report.Views, measured)
			}
		}
		where, err := p.location(ctx)
		report.URL = where.URL
		return err
	})
	report.Pass = err == nil && len(report.Totals) == 0
	return report, err
}

func sweepHasDark(ctx context.Context, p *Page, own View) (bool, error) {
	var looks [2]string
	for i, theme := range []string{"light", "dark"} {
		view := own
		view.Theme = theme
		if err := p.applyView(ctx, view); err != nil {
			return false, err
		}
		if err := p.callOn(ctx, sweepColors, nil, nil, &looks[i]); err != nil {
			return false, err
		}
	}
	return looks[0] != looks[1], nil
}

type sweepFacts struct {
	Truncated bool `json:"truncated"`
	Texts     []struct {
		Element string  `json:"element"`
		Text    string  `json:"text"`
		Size    float64 `json:"size"`
		Box     Rect    `json:"box"`
	} `json:"texts"`
	Targets []sweepTarget `json:"targets"`
}

type sweepTarget struct {
	Element string `json:"element"`
	Box     Rect   `json:"box"`
	Inline  bool   `json:"inline"`
	UASized bool   `json:"ua_sized"`
}

func sweepLayout(ctx context.Context, p *Page, view View) (SweepView, error) {
	var raw struct {
		DocumentWidth float64        `json:"documentWidth"`
		Horizontal    bool           `json:"horizontal"`
		Checked       int            `json:"checked"`
		Truncated     bool           `json:"truncated"`
		Overlaps      []LayoutIssue  `json:"overlaps"`
		Clipped       []LayoutIssue  `json:"clipped"`
		Overflowing   []LayoutIssue  `json:"overflowing"`
		Totals        map[string]int `json:"totals"`
	}
	var v SweepView
	if err := p.callOn(ctx, layoutCheck, nil, nil, &raw); err != nil {
		return v, err
	}
	var facts sweepFacts
	if err := p.callOn(ctx, sweepFactsScript, map[string]any{"targets": sweepTargetsMax}, nil, &facts); err != nil {
		return v, err
	}
	names, err := sweepNames(ctx, p)
	if err != nil {
		return v, err
	}
	v.Checked, v.Truncated = raw.Checked, raw.Truncated || facts.Truncated
	issue := func(kind string, i LayoutIssue) SweepFinding {
		return SweepFinding{Kind: kind, Element: i.Element, Box: i.Box, Value: i.Amount, Detail: i.Detail}
	}
	for _, i := range raw.Overflowing {
		v.add(issue("overflow", i))
	}
	if raw.Horizontal && len(raw.Overflowing) == 0 {
		v.add(SweepFinding{Kind: "overflow", Element: "html", Value: math.Round(raw.DocumentWidth - float64(view.Width)),
			Detail: "the page scrolls sideways"})
	}
	for _, i := range raw.Clipped {
		v.add(issue("clipped", i))
	}
	for _, i := range raw.Overlaps {
		v.add(issue("overlap", i))
	}
	for kind, total := range map[string]int{"overflow": raw.Totals["overflowing"], "clipped": raw.Totals["clipped"], "overlap": raw.Totals["overlaps"]} {
		if total > v.Totals[kind] {
			v.Totals[kind] = total
		}
	}
	for _, t := range facts.Texts {
		limit := sweepTinyText
		if sweepCJK(t.Text) {
			limit = sweepTinyCJK
		}
		if t.Size < limit {
			v.add(SweepFinding{Kind: "tiny_text", Element: t.Element, Text: t.Text, Box: t.Box, Value: t.Size, Limit: limit})
		}
	}
	limit := sweepWideTarget
	if view.Mobile {
		limit = sweepPhoneTarget
	}
	for _, t := range sweepSmallTargets(facts.Targets, limit) {
		v.add(SweepFinding{Kind: "small_target", Element: t.Element, Box: t.Box,
			Value: math.Round(math.Min(t.Box.Width, t.Box.Height)*10) / 10, Limit: limit})
	}
	for _, f := range names {
		v.add(f)
	}
	return v, nil
}

func sweepCJK(text string) bool {
	cjk, letters := 0, 0
	for _, r := range text {
		if !unicode.IsLetter(r) {
			continue
		}
		letters++
		if unicode.In(r, unicode.Hangul, unicode.Han, unicode.Hiragana, unicode.Katakana) {
			cjk++
		}
	}
	return letters > 0 && 2*cjk >= letters
}

func sweepSmallTargets(targets []sweepTarget, limit float64) []sweepTarget {
	var small []int
	for i, t := range targets {
		if !t.Inline && !t.UASized && (t.Box.Width < limit || t.Box.Height < limit) {
			small = append(small, i)
		}
	}
	center := func(r Rect) (float64, float64) { return r.X + r.Width/2, r.Y + r.Height/2 }
	radius := limit / 2
	var out []sweepTarget
	for _, i := range small {
		cx, cy := center(targets[i].Box)
		crowded := slices.ContainsFunc(small, func(j int) bool {
			ox, oy := center(targets[j].Box)
			return j != i && math.Hypot(cx-ox, cy-oy) < limit
		})
		for j, other := range targets {
			if crowded {
				break
			}
			if j == i {
				continue
			}
			r := other.Box
			nx, ny := math.Max(r.X, math.Min(cx, r.X+r.Width)), math.Max(r.Y, math.Min(cy, r.Y+r.Height))
			crowded = math.Hypot(cx-nx, cy-ny) < radius
		}
		if crowded {
			out = append(out, targets[i])
		}
	}
	return out
}

const sweepColors = `function() {
const out = [];
const add = e => { const s = getComputedStyle(e); out.push(s.color + "|" + s.backgroundColor + "|" + s.borderTopColor); };
add(document.documentElement);
const all = document.body ? [document.body, ...document.body.querySelectorAll("*")] : [];
for (const e of all.slice(0, 201)) add(e);
return out.join(";");
}`

const sweepFactsScript = `function(options) {
` + jsLabel + `
const limit = 5000;
const pick = "a[href],button,input:not([type=hidden]),select,textarea,summary,[role=button],[role=link],[role=checkbox],[role=radio],[role=switch],[role=tab],[role=menuitem]";
const box = r => ({x: r.left + scrollX, y: r.top + scrollY, width: r.width, height: r.height});
const shown = (e, s) => s.display !== "none" && s.visibility === "visible" && parseFloat(s.opacity) > 0;
let all = document.body ? Array.from(document.body.querySelectorAll("*")) : [];
const out = {truncated: all.length > limit, texts: [], targets: []};
all = all.slice(0, limit);
for (const e of all) {
  if (["SCRIPT", "STYLE", "NOSCRIPT", "TEMPLATE", "TITLE", "OPTION"].includes(e.tagName) || e.closest("sup,sub,[aria-hidden=true]")) continue;
  const own = Array.from(e.childNodes).filter(n => n.nodeType === 3 && n.textContent.trim()).map(n => n.textContent.trim()).join(" ");
  if (!own) continue;
  const s = getComputedStyle(e), r = e.getBoundingClientRect();
  if (!shown(e, s) || r.width <= 1 || r.height <= 1 || parseFloat(s.fontSize) >= 16) continue;
  out.texts.push({element: label(e), text: own.replace(/\s+/g, " ").slice(0, 60), size: parseFloat(s.fontSize), box: box(r)});
}
const targets = all.filter(e => e.matches(pick) && !e.closest(":disabled"));
const inSentence = (e, s) => {
  if (s.display !== "inline") return false;
  let block = e.parentElement;
  while (block && getComputedStyle(block).display === "inline") block = block.parentElement;
  if (!block) return false;
  const walk = document.createTreeWalker(block, NodeFilter.SHOW_TEXT);
  for (let n = walk.nextNode(); n; n = walk.nextNode()) {
    const owner = n.parentElement && n.parentElement.closest(pick);
    if (!(owner && block.contains(owner)) && n.textContent.trim()) return true;
  }
  return false;
};
let sandbox = null;
const uaSized = (e, s, r) => {
  if (!["INPUT", "SELECT", "BUTTON", "TEXTAREA"].includes(e.tagName) || s.appearance === "none") return false;
  if (!sandbox) {
    const host = document.createElement("div");
    host.style.cssText = "position:absolute;left:-10000px;top:0;visibility:hidden";
    (document.body || document.documentElement).appendChild(host);
    sandbox = {host, root: host.attachShadow({mode: "closed"})};
  }
  const c = e.cloneNode(true);
  c.removeAttribute("style"); c.removeAttribute("id");
  c.style.fontFamily = s.fontFamily; c.style.fontSize = s.fontSize; c.style.fontWeight = s.fontWeight;
  sandbox.root.appendChild(c);
  const d = c.getBoundingClientRect();
  c.remove();
  return Math.abs(d.width - r.width) <= 1 && Math.abs(d.height - r.height) <= 1;
};
for (const e of targets) {
  if (out.targets.length >= options.targets) { out.truncated = true; break; }
  const s = getComputedStyle(e), r = e.getBoundingClientRect();
  if (!shown(e, s) || r.width < 1 || r.height < 1) continue;
  out.targets.push({element: label(e), box: box(r), inline: inSentence(e, s), ua_sized: uaSized(e, s, r)});
}
if (sandbox) sandbox.host.remove();
return out;
}`
