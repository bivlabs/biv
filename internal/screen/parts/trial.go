package parts

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type TrialState string

const (
	TrialMaking TrialState = "making"
	TrialReady  TrialState = "ready"
	TrialOpened TrialState = "opened"
)

type Trial struct {
	Way   string
	State TrialState
}

type TrialPick struct {
	Kept    string
	PutAway int
}

func TrialLine(f Frame, tr Trial) string {
	c, t := f.Copy.Trial, f.Theme
	var (
		glyph, state string
		style        lipgloss.Style
	)
	switch tr.State {
	case TrialMaking:
		glyph, state, style = RunningMark(f.Spin, t.Motion), c.Making, t.Accent
	case TrialReady, TrialOpened:
		glyph, state, style = "✓", c.Ready, t.OK
	default:
		return ""
	}
	opened := ""
	if tr.State == TrialOpened {
		opened = " · " + c.Opened
	}

	mark := glyph + " "
	inner := quietInnerWidth(f, mark)
	stateW := max(ansi.StringWidth(c.Making), ansi.StringWidth(c.Ready))
	line := style.Render(mark + state)
	if way := FitText(tr.Way, max(6, inner-stateW-2-ansi.StringWidth(opened))); way != "" {
		line += strings.Repeat(" ", stateW-ansi.StringWidth(state)+2) + t.Ink.Render(way)
	}
	if opened != "" {
		line += t.Faint.Render(" · ") + t.Info.Render(c.Opened)
	}
	if widest := ansi.StringWidth(mark) + inner; ansi.StringWidth(line) > widest {
		line = ansi.Truncate(line, widest, "…")
	}
	if f.Size == Tiny {
		return line
	}
	return "  " + line
}

func TrialPickLine(f Frame, pick TrialPick) string {
	c := f.Copy.Trial
	receipt := func(way string) string {
		msg := fmt.Sprintf(c.Kept, way)
		if pick.PutAway > 0 {
			msg += " · " + formatCount(c.PutAway, pick.PutAway)
		}
		return msg
	}
	room := quietInnerWidth(f, "· ") - ansi.StringWidth(receipt(""))
	way := FitText(pick.Kept, max(6, room))
	if way == "" {
		return ""
	}
	return quietLine(f, "· ", f.Theme.Info, receipt(way))
}
