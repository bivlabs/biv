package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const settleLimit = 5 * time.Second

type ActRequest struct {
	Site    SiteAccess `json:"-"`
	Checked *Impact    `json:"-"`
	Action  string
	Ref     string
	Text    string
	Clear   bool
	Submit  bool
	Value   string
	Key     string
	DX      float64
	DY      float64
}

type ActResult struct {
	Action    string          `json:"action"`
	Ref       string          `json:"ref,omitempty"`
	Detail    string          `json:"detail"`
	Settled   bool            `json:"settled"`
	Navigated bool            `json:"navigated"`
	Snapshot  Snapshot        `json:"snapshot"`
	Target    *Target         `json:"-"`
	Keyboard  *KeyboardResult `json:"keyboard,omitempty"`
}

type CoveredError struct {
	message string
	Cover   *Target
}

func (e *CoveredError) Error() string { return e.message }

func (request ActRequest) validate() error {
	switch request.Action {
	case "dialog_accept", "dialog_dismiss":
		if request.Ref != "" || request.Text != "" {
			return errors.New("dialog actions take no ref or text")
		}
	case "click", "hover":
		if request.Ref == "" {
			return errors.New(request.Action + " needs a ref")
		}
	case "type":
		if request.Ref == "" || len(request.Text) > 4096 || request.Text == "" && !request.Clear && !request.Submit {
			return errors.New("type needs a ref and text up to 4096 bytes, clear or submit")
		}
	case "select":
		if request.Ref == "" || request.Value == "" || len(request.Value) > 512 {
			return errors.New("select needs a ref and an option value or label up to 512 bytes")
		}
	case "key":
		if _, _, err := parseKey(request.Key); err != nil {
			return err
		}
	case "keyboard":
		if request.Ref == "" || request.Key != "" && request.Key != "Enter" && request.Key != "Space" {
			return errors.New("keyboard needs a ref; key is Enter or Space")
		}
	case "scroll":
		if request.Ref == "" && request.DX == 0 && request.DY == 0 ||
			math.Abs(request.DX) > 20000 || math.Abs(request.DY) > 20000 {
			return errors.New("scroll needs a ref, dx or dy (each within 20000 CSS pixels)")
		}
	default:
		return errors.New("action must be click, type, select, key, scroll or hover")
	}
	return nil
}

func (m *Manager) Act(ctx context.Context, workspace, runID string, request ActRequest) (result ActResult, err error) {
	if err := request.validate(); err != nil {
		return result, err
	}
	result.Action, result.Ref = request.Action, request.Ref
	err = m.action(ctx, workspace, runID, func(ctx context.Context, p *Page) error {
		privateInput := p.Masked && (request.Action == "type" || request.Action == "select")
		const readOnly = "actions work on dev-server pages only; public and local pages are read, not driven"
		public := p.window && p.Masked && p.mode == "fresh" && request.Action != "keyboard"
		dialog := request.Action == "dialog_accept" || request.Action == "dialog_dismiss"
		if dialog && !public {
			return errors.New("only authorized public pages can answer dialogs")
		}
		if p.mode != "dev" && !privateInput && !public {
			return errors.New(readOnly)
		}
		if p.checkDevOwner != nil && !liveOwnedDev(ctx, p) {
			return errors.New("the current document is not on the run's development server")
		}
		if public {
			i, err := p.impact(ctx, request)
			if err != nil {
				return err
			}
			if err := i.checkPayment(); err != nil {
				return err
			}
			if request.Checked == nil || i != *request.Checked {
				return errors.New("website action target changed; read the page and try again")
			}
			if err := request.Site.allow(ctx, i.Origin); err != nil {
				return err
			}
			now, err := p.impact(ctx, request)
			if err != nil {
				return err
			}
			if err := now.checkPayment(); err != nil {
				return err
			}
			if now != i {
				return errors.New("website action target changed while waiting for permission")
			}
			p.gateMu.Lock()
			if p.navigation != i.Navigation {
				p.gateMu.Unlock()
				return ErrStaleRef
			}
			err = p.setSite(ctx, i.Origin)
			p.gateMu.Unlock()
			if err != nil {
				return err
			}
			if dialog {
				if err := p.answerDialog(ctx, request); err != nil {
					return err
				}
				result.Detail = request.Action
				result.Snapshot, err = p.snapshot(ctx, SnapshotRequest{})
				return err
			}
			var cancel context.CancelFunc
			ctx, cancel = context.WithCancel(ctx)
			defer cancel()
			p.ev.Lock()
			p.interrupt = cancel
			p.ev.Unlock()
			defer func() { p.ev.Lock(); p.interrupt = nil; p.ev.Unlock() }()
		}
		var target refTarget
		if request.Ref != "" {
			var err error
			if target, err = p.resolve(request.Ref); err != nil {
				return err
			}
			result.Target = p.snap.target(request.Ref)
		}
		if privateInput {
			secret, err := secretNode(ctx, p.conn, target.Session, target.Backend)
			if err != nil {
				return err
			}
			if secret || target.secret {
				return errors.New("the user types this field during the sign-in handoff")
			}
			if !public {
				return errors.New(readOnly)
			}
		}
		p.ev.Lock()
		before := p.document
		p.ev.Unlock()
		if request.Action == "keyboard" {
			return p.keyboard(ctx, request, target, before, &result)
		}
		detail, err := p.act(ctx, request, target)
		if d := p.pendingDialog(); d.Origin != "" {
			result.Detail = "The page opened a dialog."
			result.Snapshot = p.dialogSnapshot(d)
			return nil
		}
		if err != nil {
			return err
		}
		result.Detail = detail
		result.Settled = p.settle(ctx, before)
		p.ev.Lock()
		result.Navigated = p.document != before
		p.ev.Unlock()
		result.Snapshot, err = p.snapshot(ctx, SnapshotRequest{})
		return err
	})
	return result, err
}

func (p *Page) act(ctx context.Context, request ActRequest, target refTarget) (string, error) {
	switch request.Action {
	case "click", "hover":
		x, y, err := p.point(ctx, target, request.Ref)
		if err != nil {
			return "", err
		}
		if err := p.mouse(ctx, map[string]any{"type": "mouseMoved", "x": x, "y": y}); err != nil {
			return "", err
		}
		if request.Action == "hover" {
			return fmt.Sprintf("pointer over %s at %.0f,%.0f", request.Ref, x, y), nil
		}
		for _, kind := range []string{"mousePressed", "mouseReleased"} {
			if err := p.mouse(ctx, map[string]any{"type": kind, "x": x, "y": y, "button": "left", "buttons": 1, "clickCount": 1}); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("clicked %s at %.0f,%.0f", request.Ref, x, y), nil
	case "type":
		if err := p.focus(ctx, target); err != nil {
			return "", err
		}
		if request.Clear {
			if err := p.callElement(ctx, target, selectContents, nil, nil); err != nil {
				return "", err
			}
			if request.Text == "" {
				if err := p.press(ctx, "Delete"); err != nil {
					return "", err
				}
			}
		}
		if request.Text != "" {
			if err := p.conn.call(ctx, p.session, "Input.insertText", map[string]any{"text": request.Text}, nil); err != nil {
				return "", err
			}
		}
		detail := fmt.Sprintf("typed %d characters into %s", utf8.RuneCountInString(request.Text), request.Ref)
		if request.Submit {
			detail += " and pressed Enter"
			return detail, p.press(ctx, "Enter")
		}
		return detail, nil
	case "select":
		var chosen struct {
			Value string `json:"value"`
			Label string `json:"label"`
			Error string `json:"error"`
		}
		if err := p.callElement(ctx, target, selectOption, request.Value, &chosen); err != nil {
			return "", err
		}
		if chosen.Error != "" {
			return "", errors.New(chosen.Error)
		}
		return fmt.Sprintf("selected %q (value %q) in %s", chosen.Label, chosen.Value, request.Ref), nil
	case "key":
		if request.Ref != "" {
			if err := p.focus(ctx, target); err != nil {
				return "", err
			}
		}
		return "pressed " + request.Key, p.press(ctx, request.Key)
	default:
		x, y := float64(p.view.Width)/2, float64(p.view.Height)/2
		if request.Ref != "" {
			box, err := p.box(ctx, target)
			if err != nil {
				return "", err
			}
			if request.DX == 0 && request.DY == 0 {
				return "scrolled " + request.Ref + " into view", nil
			}
			if visible, ok := p.visible(box); ok {
				x, y = visible.X+visible.Width/2, visible.Y+visible.Height/2
			}
		}
		if err := p.mouse(ctx, map[string]any{"type": "mouseWheel", "x": x, "y": y, "deltaX": request.DX, "deltaY": request.DY}); err != nil {
			return "", err
		}
		var position struct {
			X float64 `json:"x"`
			Y float64 `json:"y"`
		}
		if _, err := p.evaluate(ctx, `new Promise(r => requestAnimationFrame(() => r({x: scrollX, y: scrollY})))`, &position); err != nil {
			return "", err
		}
		return fmt.Sprintf("wheel %.0f,%.0f at %.0f,%.0f; page scrolled to %.0f,%.0f", request.DX, request.DY, x, y, position.X, position.Y), nil
	}
}

func (p *Page) visible(box Rect) (Rect, bool) {
	left, top := math.Max(box.X, 0), math.Max(box.Y, 0)
	right, bottom := math.Min(box.X+box.Width, float64(p.view.Width)), math.Min(box.Y+box.Height, float64(p.view.Height))
	return Rect{X: left, Y: top, Width: right - left, Height: bottom - top}, right-left >= 1 && bottom-top >= 1
}

func (p *Page) point(ctx context.Context, target refTarget, ref string) (float64, float64, error) {
	box, err := p.box(ctx, target)
	if err != nil {
		return 0, 0, err
	}
	visible, ok := p.visible(box)
	if !ok {
		return 0, 0, fmt.Errorf("%s is outside the viewport even after scrolling it into view", ref)
	}
	x, y := math.Floor(visible.X+visible.Width/2), math.Floor(visible.Y+visible.Height/2)
	if target.Owner != nil || target.Frame != "" {
		return x, y, nil
	}
	var hit struct {
		Backend int `json:"backendNodeId"`
	}
	if err := p.conn.call(ctx, p.session, "DOM.getNodeForLocation", map[string]any{
		"x": int(x), "y": int(y), "ignorePointerEventsNone": true}, &hit); err != nil {
		return 0, 0, err
	}
	var cover string
	if err := p.callNodes(ctx, coveringElement, nil, []int{target.Backend, hit.Backend}, &cover); err != nil {
		return 0, 0, err
	}
	if cover != "" {
		return 0, 0, &CoveredError{Cover: p.cover(ctx, hit.Backend),
			message: fmt.Sprintf("%s is covered at %.0f,%.0f by %s, so nothing was done; the overlap is a finding", ref, x, y, cover)}
	}
	return x, y, nil
}

func (p *Page) cover(ctx context.Context, backend int) *Target {
	var tree struct {
		Nodes []axNode `json:"nodes"`
	}
	if err := p.conn.call(ctx, p.session, "Accessibility.getPartialAXTree",
		map[string]any{"backendNodeId": backend, "fetchRelatives": true}, &tree); err != nil {
		return nil
	}
	return p.snap.nearest(newFrameDoc(p.session, tree.Nodes), backend)
}

func (p *Page) mouse(ctx context.Context, params map[string]any) error {
	return p.conn.call(ctx, p.session, "Input.dispatchMouseEvent", params, nil)
}

func (p *Page) focus(ctx context.Context, target refTarget) error {
	err := p.conn.call(ctx, target.Session, "DOM.focus", map[string]any{"backendNodeId": target.Backend}, nil)
	if cdpGone(err) {
		return fmt.Errorf("%w: %v", ErrStaleRef, err)
	}
	return err
}

func (p *Page) callElement(ctx context.Context, target refTarget, function string, argument any, value any) error {
	var resolved struct {
		Object struct {
			ID string `json:"objectId"`
		} `json:"object"`
	}
	if err := p.conn.call(ctx, target.Session, "DOM.resolveNode", map[string]any{"backendNodeId": target.Backend}, &resolved); err != nil {
		if cdpGone(err) {
			return fmt.Errorf("%w: %v", ErrStaleRef, err)
		}
		return err
	}
	var reply struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	params := map[string]any{"functionDeclaration": function, "objectId": resolved.Object.ID,
		"arguments": []map[string]any{{"value": argument}}, "returnByValue": true}
	if err := p.conn.call(ctx, target.Session, "Runtime.callFunctionOn", params, &reply); err != nil {
		return err
	}
	if reply.Exception != nil {
		return fmt.Errorf("the element action failed: %s", reply.Exception.Text)
	}
	if value == nil {
		return nil
	}
	return remarshal(reply.Result.Value, value)
}

type key struct {
	name, code string
	vk         int
	text       string
}

var namedKeys = map[string]key{
	"Enter": {"Enter", "Enter", 13, "\r"}, "Tab": {"Tab", "Tab", 9, ""}, "Escape": {"Escape", "Escape", 27, ""},
	"Backspace": {"Backspace", "Backspace", 8, ""}, "Delete": {"Delete", "Delete", 46, ""}, "Space": {" ", "Space", 32, " "},
	"ArrowUp": {"ArrowUp", "ArrowUp", 38, ""}, "ArrowDown": {"ArrowDown", "ArrowDown", 40, ""},
	"ArrowLeft": {"ArrowLeft", "ArrowLeft", 37, ""}, "ArrowRight": {"ArrowRight", "ArrowRight", 39, ""},
	"Home": {"Home", "Home", 36, ""}, "End": {"End", "End", 35, ""}, "PageUp": {"PageUp", "PageUp", 33, ""},
	"PageDown": {"PageDown", "PageDown", 34, ""},
}

func parseKey(spec string) (key, int, error) {
	invalid := errors.New("key must be Enter, Tab, Escape, Backspace, Delete, Space, an arrow, Home, End, PageUp, PageDown or one character, after Shift+, Control+, Alt+ or Meta+")
	if spec == "" || len(spec) > 64 {
		return key{}, 0, invalid
	}
	name, prefixes := spec, []string(nil)
	if i := strings.LastIndex(spec[:len(spec)-1], "+"); i >= 0 {
		name, prefixes = spec[i+1:], strings.Split(spec[:i], "+")
	}
	modifiers := 0
	for _, name := range prefixes {
		bit := map[string]int{"Alt": 1, "Control": 2, "Meta": 4, "Shift": 8}[name]
		if bit == 0 || modifiers&bit != 0 {
			return key{}, 0, invalid
		}
		modifiers |= bit
	}
	k, ok := namedKeys[name]
	if !ok {
		r, size := utf8.DecodeRuneInString(name)
		if size != len(name) || r == utf8.RuneError || !unicode.IsPrint(r) {
			return key{}, 0, invalid
		}
		k = key{name: name, text: name}
		switch {
		case r < 128 && unicode.IsLetter(r):
			upper := unicode.ToUpper(r)
			k.code, k.vk = "Key"+string(upper), int(upper)
			if modifiers&8 != 0 {
				k.name, k.text = string(upper), string(upper)
			}
		case r >= '0' && r <= '9':
			k.code, k.vk = "Digit"+name, int(r)
		}
	}
	if modifiers&(2|4) != 0 {
		k.text = ""
	}
	return k, modifiers, nil
}

func (p *Page) press(ctx context.Context, spec string) error {
	k, modifiers, err := parseKey(spec)
	if err != nil {
		return err
	}
	down := map[string]any{"type": "rawKeyDown", "key": k.name, "code": k.code, "windowsVirtualKeyCode": k.vk,
		"nativeVirtualKeyCode": k.vk, "modifiers": modifiers}
	if k.text != "" {
		down["type"], down["text"], down["unmodifiedText"] = "keyDown", k.text, k.text
	}
	if err := p.conn.call(ctx, p.session, "Input.dispatchKeyEvent", down, nil); err != nil {
		return err
	}
	return p.conn.call(ctx, p.session, "Input.dispatchKeyEvent", map[string]any{"type": "keyUp", "key": k.name,
		"code": k.code, "windowsVirtualKeyCode": k.vk, "nativeVirtualKeyCode": k.vk, "modifiers": modifiers}, nil)
}

func (p *Page) settle(ctx context.Context, before string) bool {
	bounded, cancel := context.WithTimeout(ctx, settleLimit)
	defer cancel()
	_, framesErr := p.evaluate(bounded, `new Promise(r => {
requestAnimationFrame(() => requestAnimationFrame(() => r(true))); setTimeout(() => r(false), 250); })`, nil)
	if idle, err := p.networkIdle(bounded); err != nil || !idle {
		return false
	}
	p.ev.Lock()
	document := p.document
	p.ev.Unlock()
	if document == before {
		return framesErr == nil
	}
	return p.loads.wait(bounded, document, p.conn.disconnected()) == nil
}

func remarshal(from any, to any) error {
	data, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, to)
}

var selectContents = `function() {
if (typeof this.select === "function") { this.select(); return; }
const range = document.createRange(); range.selectNodeContents(this);
const selection = getSelection(); selection.removeAllRanges(); selection.addRange(range);
}`

var selectOption = `function(want) {
if (this.tagName !== "SELECT") return {error: "the element is not a select; click it and choose an option instead"};
const options = Array.from(this.options);
const option = options.find(o => o.value === want) || options.find(o => o.label.trim() === want || o.text.trim() === want);
if (!option) return {error: "no option with value or label " + JSON.stringify(want) + "; options: " +
  options.slice(0, 20).map(o => JSON.stringify(o.label || o.value)).join(", ")};
if (option.disabled) return {error: "the option " + JSON.stringify(want) + " is disabled"};
this.focus(); option.selected = true;
this.dispatchEvent(new Event("input", {bubbles: true}));
this.dispatchEvent(new Event("change", {bubbles: true}));
return {value: option.value, label: option.label};
}`

const jsLabel = `const label = e => {
if (!e) return "another node";
let s = e.tagName.toLowerCase();
if (e.id) s += "#" + e.id;
const classes = typeof e.className === "string" ? e.className.trim().split(/\s+/).filter(Boolean).slice(0, 2) : [];
if (classes.length) s += "." + classes.join(".");
const text = (e.innerText || e.getAttribute("aria-label") || "").trim().replace(/\s+/g, " ").slice(0, 60);
return text ? s + " " + JSON.stringify(text) : s;
};`

var coveringElement = `function(options, target, hit) {
` + jsLabel + `
for (let n = hit; n; n = n.parentNode || n.host) if (n === target) return "";
return label(hit && hit.nodeType === 1 ? hit : hit && hit.parentElement);
}`
