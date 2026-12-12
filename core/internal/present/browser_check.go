package present

import (
	"strings"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/protocol"
)

func checkKind(action string) string {
	if action == "keyboard" {
		return action
	}
	return ""
}

var sweepFound = map[string]phrase{"overflow": sweepOverflow, "low_contrast": sweepContrast,
	"unlabeled": sweepLabel, "unnamed": sweepName}

func knownSize(s string) string {
	if s == "mobile" || s == "desktop" {
		return s
	}
	return ""
}

func browserWords(w *phrases, d *protocol.ItemDetail, action string, receipt *core.BrowserAction) protocol.Display {
	key, title := pageLooked, pageLooked
	var name, role string
	switch d.Tool {
	case "browser_open":
		title, key = pageOpened, pageOpened
		switch d.Check.Size {
		case "desktop":
			key = desktopOpen
		case "mobile":
			key = mobileOpen
		}
	case "browser_screenshot":
		switch d.Check.Size {
		case "desktop":
			key = desktopLook
		case "mobile":
			key = mobileLook
		}
	case "browser_read", "browser_snapshot":
		key = pageInspect
	case "browser_console":
		key = pageConsole
	case "browser_act":
		title, key = pageUsed, pageUsed
		if receipt != nil && receipt.Target != nil {
			role = receipt.Target.Role
			name = clipCells(strings.Join(strings.Fields(evidenceText(receipt.Target.Name)), " "), 14)
		}
		switch action {
		case "click":
			switch {
			case name == "":
				key = pageClick
			case role == "button":
				key = buttonClick
			case role == "checkbox":
				key = checkboxClick
			default:
				key = namedClick
			}
		case "type":
			key = pageType
			if name != "" {
				key = namedType
			}
		case "keyboard":
			key = pageKeyboard
			if name != "" {
				key = namedKeyboard
			}
			if receipt != nil && receipt.Act != nil && receipt.Act.Keyboard != nil && !receipt.Act.Keyboard.Pass {
				key = keyboardMissed
			}
		}
	}
	words := w[key]
	words.Title = w[title].Title
	words.Doing = strings.Replace(words.Doing, "#1", name, 1)
	words.Done = strings.Replace(words.Done, "#1", name, 1)
	return words
}
