package browser

import (
	"cmp"
	"context"
	"errors"
	"fmt"
)

const keyboardPathLimit = 16

type KeyboardResult struct {
	Reached      bool     `json:"reached"`
	Presses      int      `json:"presses"`
	Limit        int      `json:"limit"`
	FocusVisible bool     `json:"focus_visible"`
	Key          string   `json:"key"`
	Activated    bool     `json:"activated"`
	Changed      bool     `json:"changed"`
	Pass         bool     `json:"pass"`
	Path         []string `json:"path,omitempty"`
}

func keyboardLimit(refs int) int { return min(max(refs+1, 8), 64) }

func (p *Page) keyboard(ctx context.Context, request ActRequest, target refTarget, before string, result *ActResult) error {
	k := &KeyboardResult{Key: cmp.Or(request.Key, "Enter"), Limit: keyboardLimit(len(p.snap.refs))}
	result.Keyboard = k
	var start struct {
		Style string `json:"style"`
	}
	if err := p.callElement(ctx, target, keyboardStart, nil, &start); err != nil {
		return err
	}
	for !k.Reached && k.Presses < k.Limit {
		if err := p.press(ctx, "Tab"); err != nil {
			return err
		}
		k.Presses++
		var at struct {
			On      bool   `json:"on"`
			Visible bool   `json:"visible"`
			Label   string `json:"label"`
		}
		if err := p.callElement(ctx, target, keyboardFocus, start.Style, &at); err != nil {
			return err
		}
		if at.Label != "" && len(k.Path) < keyboardPathLimit {
			k.Path = append(k.Path, at.Label)
		}
		k.Reached, k.FocusVisible = at.On, at.Visible
	}
	result.Detail = fmt.Sprintf("Tab did not reach %s in %d presses", request.Ref, k.Presses)
	if k.Reached {
		if err := p.callElement(ctx, target, keyboardArm, nil, nil); err != nil {
			return err
		}
		if err := p.press(ctx, k.Key); err != nil {
			return err
		}
		result.Detail = fmt.Sprintf("Tab reached %s after %d presses; pressed %s", request.Ref, k.Presses, k.Key)
	}
	if d := p.pendingDialog(); d.Origin != "" {
		k.Changed = k.Reached
		k.Pass = k.Reached && k.FocusVisible
		result.Detail = "The page opened a dialog."
		result.Snapshot = p.dialogSnapshot(d)
		return nil
	}
	result.Settled = p.settle(ctx, before)
	p.ev.Lock()
	result.Navigated = p.document != before
	p.ev.Unlock()
	if k.Reached {
		var seen struct {
			Clicked   bool `json:"clicked"`
			Mutations int  `json:"mutations"`
		}
		gone := result.Navigated
		if !gone {
			err := p.callElement(ctx, target, keyboardRead, nil, &seen)
			if gone = errors.Is(err, ErrStaleRef); err != nil && !gone {
				return err
			}
		}
		k.Activated, k.Changed = seen.Clicked, gone || seen.Mutations > 0
	}
	k.Pass = k.Reached && k.FocusVisible && (k.Activated || k.Changed)
	var err error
	result.Snapshot, err = p.snapshot(ctx, SnapshotRequest{})
	return err
}

var keyboardStart = `function() {
const doc = this.ownerDocument, root = doc.documentElement;
if (doc.activeElement && doc.activeElement !== doc.body) doc.activeElement.blur();
const old = root.getAttribute("tabindex");
root.setAttribute("tabindex", "-1"); root.focus({preventScroll: true}); root.blur();
if (old === null) root.removeAttribute("tabindex"); else root.setAttribute("tabindex", old);
` + jsFocusLook + `
return {style: look(this)};
}`

var keyboardFocus = `function(unfocused) {
` + jsLabel + jsFocusLook + `
let a = this.ownerDocument.activeElement;
while (a && a.shadowRoot && a.shadowRoot.activeElement) a = a.shadowRoot.activeElement;
const none = !a || a === this.ownerDocument.body || a === this.ownerDocument.documentElement;
const on = !none && (a === this || this.contains(a));
const s = on ? getComputedStyle(a) : null;
const ring = s && (s.outlineStyle !== "none" && s.outlineWidth !== "0px" || s.boxShadow !== "none");
const visible = on && a.matches(":focus-visible") && (look(this) !== unfocused || a !== this && ring);
return {on, visible, label: none ? "" : label(a)};
}`

const jsFocusLook = `const look = e => { const s = getComputedStyle(e);
return [s.outlineStyle, s.outlineWidth, s.outlineColor, s.boxShadow, s.borderColor, s.backgroundColor, s.color, s.textDecorationLine].join("|"); };
`

var keyboardArm = `function() {
const seen = {clicked: false, mutations: 0, observer: new MutationObserver(r => { seen.mutations += r.length; })};
seen.observer.observe(this.ownerDocument, {subtree: true, childList: true, attributes: true, characterData: true});
this.addEventListener("click", () => { seen.clicked = true; }, {once: true, capture: true});
if (this.form) this.form.addEventListener("submit", () => { seen.clicked = true; }, {once: true, capture: true});
this[Symbol.for("biv-core.keyboard")] = seen;
}`

var keyboardRead = `function() {
const key = Symbol.for("biv-core.keyboard"), seen = this[key];
if (!seen) return {clicked: false, mutations: 0};
seen.observer.disconnect(); delete this[key];
return {clicked: seen.clicked, mutations: seen.mutations};
}`
