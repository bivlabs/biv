package parts

import (
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func (f Frame) GateFooter(status, keys string, now time.Time) string {
	f.Full = true
	t := f.Theme
	var left string
	switch {
	case strings.HasPrefix(status, "○ "):
		left = f.bar(t.OK).Render("○ ") + f.bar(t.Dim).Render(strings.TrimPrefix(status, "○ "))
	case status == "● "+f.Copy.Working:
		left = f.bar(t.Accent).Render("● ") + f.bar(t.Dim).Render(f.Copy.Working)
	case strings.HasPrefix(status, "?"):
		left = f.bar(t.Accent).Render(status)
	case strings.HasPrefix(status, "!"), strings.HasPrefix(status, "●"):
		left = f.bar(t.Warn).Render(status)
	case strings.HasPrefix(status, "✗"):
		left = f.bar(t.Bad).Render(status)
	default:
		left = f.bar(t.Dim).Render(status)
	}
	sep := f.bar(t.Faint).Render(" · ")
	left += f.conversationMarks(sep)
	if f.AccountWarning != "" {
		left += sep + f.bar(f.Theme.Warn).Render(f.AccountWarning)
	}
	label, reset, more := f.planLabels(now)
	secondary := "Ctrl+R " + f.Copy.Recent
	if f.Started {
		secondary = "Ctrl+O " + f.Copy.Footer.Details
	}
	wideKeys := "/limits " + f.Copy.Limits + " · " + secondary + " · ? " + f.Copy.Help
	room := f.Width - ansi.StringWidth(left+sep) - max(ansi.StringWidth(keys), ansi.StringWidth(wideKeys)) - 1
	if bars := f.miniPlans(now, sep, room); bars != "" {
		label, reset, more = bars, "", nil
	}
	fallback := "? " + f.Copy.Help
	if f.ControlActive && f.Copy.StopControl != "" && ansi.StringWidth(f.Copy.StopControl)+1 <= f.Width {
		fallback = f.Copy.StopControl
	}
	if f.Size == Compact {
		keys = fallback
	}
	if label != "" {
		planRoom := f.Width - ansi.StringWidth(left+sep+keys) - 1
		if len(more) > 0 {
			joined := f.joinPlans(label+reset, more, now, sep, planRoom)
			if ansi.StringWidth(joined) <= planRoom {
				left += sep + joined
			} else {
				left += sep + label
			}
		} else if ansi.StringWidth(left+sep+label+reset+keys)+1 <= f.Width {
			left += sep + label + reset
		} else {
			left += sep + label
		}
	}
	if ansi.StringWidth(left+keys)+1 > f.Width {
		keys = fallback
	}
	return f.split(ansi.Truncate(left, f.Width-ansi.StringWidth(keys)-1, "…"), f.bar(t.Dim).Render(keys))
}

func (f Frame) Card(title, count, hint string, body []string, focus, height int, accent lipgloss.Style) ([]string, int) {
	w := f.Block - 4
	t := f.Theme
	border := t.Border.Inherit(t.Band).Render
	title = fit(strings.TrimSuffix(oneLine(title), "."), min(48, w-ansi.StringWidth(count)-4))
	bar := max(1, w-ansi.StringWidth(title+count)-4)
	mark := accent.Bold(true).Inherit(t.Band).Render
	surface, reset, _ := strings.Cut(t.Band.Render("x"), "x")
	rule := " " + strings.Repeat("─", bar) + " "
	end := border(rule) + t.Dim.Inherit(t.Band).Render(count) + border(" ─╮")
	if surface == "" {
		border = t.Faint.Render
		end = border(rule + count + " ─╮")
	}
	rows := []string{"  " + border("╭─ ") + mark(title) + end}
	hints := strings.Split(hint, "\n")
	room := max(1, height-3-len(hints))
	top := max(0, focus-room+1)
	row := func(s string) string {
		s = ansi.Truncate(s, w, "…")
		line := s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
		if reset != "" {
			line = surface + strings.ReplaceAll(line, reset, reset+surface) + reset
		}
		return "  " + mark("▌ ") + line + border(" │")
	}
	for _, line := range body[top:min(len(body), top+room)] {
		rows = append(rows, row(line))
	}
	rows = append(rows, row(""))
	for n, h := range hints {
		if n == len(hints)-1 && !strings.Contains(h, "\x1b[") {
			h = t.Dim.Bold(true).Render(h)
		}
		rows = append(rows, row(h))
	}
	return append(rows, "  "+border("╰"+strings.Repeat("─", w+2)+"╯")), top
}
