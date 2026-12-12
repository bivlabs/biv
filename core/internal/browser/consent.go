package browser

import (
	"context"
	"math"
	"strings"
	"unicode"
)

const (
	consentDeclined = "declined"
	consentHidden   = "hidden"
	consentNone     = "none"
	consentWall     = "wall"

	consentEdgeShare = 0.3
	consentWallShare = 0.5
)

var (
	consentWords = []string{"cookie", "cookies", "consent", "gdpr", "einwilligung", "consentement", "consentimiento",
		"consenso", "toestemming", "쿠키", "クッキー", "同意"}
	consentDecline = []string{"reject", "reject all", "decline", "deny", "refuse", "necessary only", "only necessary",
		"essential only", "only essential", "necessary cookies only", "essential cookies only", "continue without accepting",
		"ablehnen", "nur notwendige", "refuser", "tout refuser", "continuer sans accepter", "rechazar", "rifiuta",
		"weigeren", "afwijzen", "거부", "거절", "필수만", "필수 쿠키만", "拒否", "拒绝", "必要なもののみ", "仅必要"}
	consentAccept = []string{"accept", "agree", "allow", "ok", "okay", "got it", "consent", "akzeptieren", "zustimmen",
		"annehmen", "accepter", "aceptar", "accetta", "accetto", "accepteren", "akkoord", "동의", "수락", "허용", "확인",
		"同意", "許可", "承諾", "接受", "允许"}
)

type consentFacts struct {
	Width  float64        `json:"width"`
	Height float64        `json:"height"`
	Layers []consentLayer `json:"layers"`
}

type consentLayer struct {
	Element  string           `json:"element"`
	Box      Rect             `json:"box"`
	Modal    bool             `json:"modal"`
	Frame    bool             `json:"frame"`
	Centre   bool             `json:"centre"`
	Text     string           `json:"text"`
	Controls []consentControl `json:"controls"`
}

type consentControl struct {
	Name string `json:"name"`
	Link bool   `json:"link"`
}

func consentMatch(text string, words []string) bool {
	text = strings.ToLower(text)
	spaced := " " + strings.Join(strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }), " ") + " "
	for _, w := range words {
		if strings.IndexFunc(w, func(r rune) bool { return r > unicode.MaxLatin1 }) >= 0 {
			if strings.Contains(text, w) {
				return true
			}
		} else if strings.Contains(spaced, " "+w+" ") {
			return true
		}
	}
	return false
}

func consentDeclineControl(l consentLayer) int {
	for i, c := range l.Controls {
		if !c.Link && consentMatch(c.Name, consentDecline) && !consentMatch(c.Name, consentAccept) {
			return i
		}
	}
	return -1
}

func (f consentFacts) banner(l consentLayer) bool {
	b := l.Box
	edge := b.X <= 1 || b.Y <= 1 || b.X+b.Width >= f.Width-1 || b.Y+b.Height >= f.Height-1
	return (l.Modal || edge && b.Width >= consentEdgeShare*f.Width) && consentMatch(l.Text, consentWords)
}

func (f consentFacts) blocks(l consentLayer) bool {
	b := l.Box
	w := math.Max(0, math.Min(b.X+b.Width, f.Width)-math.Max(b.X, 0))
	h := math.Max(0, math.Min(b.Y+b.Height, f.Height)-math.Max(b.Y, 0))
	large := f.Width > 0 && f.Height > 0 && w*h >= consentWallShare*f.Width*f.Height
	return l.Centre && (l.Modal || large && (l.Frame || consentMatch(l.Text, consentWords)))
}

func (f consentFacts) banners() []int {
	var out []int
	for i, l := range f.Layers {
		if f.banner(l) {
			out = append(out, i)
		}
	}
	return out
}

func consentClear(ctx context.Context, p *Page) (string, error) {
	var facts consentFacts
	if err := p.callOn(ctx, consentLayersScript, nil, nil, &facts); err != nil {
		return "", err
	}
	state, banners := consentNone, facts.banners()
	if len(banners) > 0 {
		state = consentHidden
	}
	if len(banners) > 0 && p.mode == "fresh" && !p.window {
		for _, i := range banners {
			control := consentDeclineControl(facts.Layers[i])
			if control < 0 {
				continue
			}
			var pressed bool
			if err := p.callOn(ctx, consentPress, map[string]int{"layer": i, "control": control}, nil, &pressed); err != nil {
				return "", err
			}
			if pressed {
				state = consentDeclined
				if err := p.callOn(ctx, consentLayersScript, nil, nil, &facts); err != nil {
					return "", err
				}
				banners = facts.banners()
			}
			break
		}
	}
	if len(banners) > 0 {
		if err := p.callOn(ctx, consentHide, map[string]any{"layers": banners}, nil, nil); err != nil {
			return "", err
		}
		if err := p.callOn(ctx, consentLayersScript, nil, nil, &facts); err != nil {
			return "", err
		}
	}
	for _, l := range facts.Layers {
		if facts.blocks(l) {
			return consentWall, nil
		}
	}
	return state, nil
}

const consentFind = `const consentPick = "button,[role=button],input[type=button],input[type=submit],a";
const consentLayers = () => {
  const out = [];
  const all = document.body ? Array.from(document.body.querySelectorAll("*")).slice(0, 5000) : [];
  for (const e of all) {
    if (out.length >= 30) break;
    if (out.some(o => o.contains(e)) || e.hasAttribute("data-biv-core-hidden")) continue;
    const s = getComputedStyle(e);
    const layer = s.position === "fixed" || s.position === "sticky" || e.matches("dialog[open],[role=dialog],[role=alertdialog],[aria-modal=true]");
    if (!layer || s.display === "none" || s.visibility !== "visible" || parseFloat(s.opacity) === 0) continue;
    const r = e.getBoundingClientRect();
    if (r.width < 1 || r.height < 1 || r.bottom <= 0 || r.right <= 0 || r.top >= innerHeight || r.left >= innerWidth) continue;
    out.push(e);
  }
  return out;
};
const consentControls = e => Array.from(e.querySelectorAll(consentPick)).slice(0, 30);
`

const consentLayersScript = `function() {
` + jsLabel + consentFind + `
const top = document.elementFromPoint(innerWidth / 2, innerHeight / 2);
return {width: innerWidth, height: innerHeight, layers: consentLayers().map(e => {
  const r = e.getBoundingClientRect();
  return {element: label(e), box: {x: r.left, y: r.top, width: r.width, height: r.height},
    modal: e.matches("[aria-modal=true]") || e.matches("dialog:modal"), frame: e.tagName === "IFRAME" || !!e.querySelector("iframe"),
    centre: !!top && e.contains(top), text: (e.innerText || "").replace(/\s+/g, " ").trim().slice(0, 2000),
    controls: consentControls(e).map(c => {
      const href = c.tagName === "A" ? (c.getAttribute("href") || "") : "";
      return {name: (c.getAttribute("aria-label") || c.innerText || c.value || "").replace(/\s+/g, " ").trim().slice(0, 80),
        link: href !== "" && !/^(#|javascript:)/i.test(href)};
    })};
})};
}`

const consentPress = `function(o) {
` + consentFind + `
const layer = consentLayers()[o.layer];
const control = layer && consentControls(layer)[o.control];
if (!control) return false;
control.click();
return true;
}`

const consentHide = `function(o) {
` + consentFind + `
const mark = "--biv-core-consent", attr = "data-biv-core-hidden";
document.adoptedStyleSheets = document.adoptedStyleSheets.filter(s => !(s.cssRules.length && s.cssRules[0].cssText.includes(mark)));
for (const e of document.querySelectorAll("[" + attr + "]")) e.removeAttribute(attr);
if (!o || !o.layers || !o.layers.length) return true;
const layers = consentLayers();
for (const i of o.layers) if (layers[i]) layers[i].setAttribute(attr, "");
const sheet = new CSSStyleSheet();
sheet.replaceSync("[" + attr + "] { " + mark + ": 1; display: none !important; } html, body { overflow: auto !important; }");
document.adoptedStyleSheets = [...document.adoptedStyleSheets, sheet];
return true;
}`
