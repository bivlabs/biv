package screen

import (
	"fmt"
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

func checkMember(i p.Item) bool {
	return i.Kind == p.ItemTool && i.Detail != nil && i.Detail.Check != nil && (i.State == p.ItemRunning || i.State == p.ItemCompleted)
}

func burstLine(m *Model, members []p.ItemID, live bool) string {
	f := m.frame
	c := f.Copy.Browser
	var errors *int
	round := 0
	var desktop, mobile, keyboard, keyboardMissed bool
	current := m.state.Items[members[len(members)-1]]
	for _, id := range members {
		i := m.state.Items[id]
		check := i.Detail.Check
		if check.Again {
			round = 1
		}
		if check.Errors != nil {
			errors = check.Errors
		}
		desktop = desktop || check.Size == "desktop"
		mobile = mobile || check.Size == "mobile"
		keyboard = keyboard || check.Kind == "keyboard"
		keyboardMissed = keyboardMissed || check.Missed
		if i.State == p.ItemRunning {
			current = i
		}
	}
	n := len(members)
	t := f.Theme
	mark, style, scopeStyle := "✓", t.OK, t.Dim
	var words string
	var scope []string
	if live {
		mark, style, scopeStyle = parts.RunningMark(m.spin, t.Motion), t.Tool, t.Faint
		words = c.Live[round]
		if round == 1 && f.Size == parts.Compact && c.CompactAgain != "" {
			words = c.CompactAgain
		}
		words = t.Ink.Bold(true).Render(words) + t.Faint.Render(" · ") + t.Dim.Render(parts.BoundDisplay(current.Display, 60).Doing)
		if n >= 2 {
			scope = append(scope, fmt.Sprintf(c.Step, n))
		}
	} else {
		switch {
		case errors == nil:
			words = c.Unread[round]
		case *errors == 0:
			words = c.Clear[round]
		default:
			mark, style = "!", f.Theme.Warn
			format := c.Issue[round]
			if *errors > 1 && c.Issues[round] != "" {
				format = c.Issues[round]
			}
			words = fmt.Sprintf(format, *errors)
		}
		if keyboardMissed {
			mark, style = "!", f.Theme.Warn
		}
		switch {
		case desktop && mobile:
			scope = append(scope, c.Both)
		case desktop:
			scope = append(scope, c.Desktop)
		case mobile:
			scope = append(scope, c.Mobile)
		}
		keyboardWord := c.Keyboard
		if keyboardMissed {
			keyboardWord = c.KeyboardMissed
		}
		keyboard = keyboard && keyboardWord != ""
		if keyboard {
			scope = append(scope, keyboardWord)
		}
		if n >= 2 {
			scope = append(scope, fmt.Sprintf(c.Checks, n))
		}
		if keyboard && (desktop || mobile) && ansi.StringWidth(words+" ("+strings.Join(scope, " · ")+")") > f.Prose-2 {
			scope = append([]string{scope[0] + m.words(", ", "·") + scope[1]}, scope[2:]...)
		}
		words = t.Ink.Render(words)
	}
	if len(scope) > 0 {
		words += scopeStyle.Render(" (" + strings.Join(scope, " · ") + ")")
	}
	return "  " + style.Bold(true).Render(mark+" ") + ansi.Truncate(words, f.Prose-2, "…")
}
