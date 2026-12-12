package parts

import (
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/x/ansi"
)

type PartRowsState struct {
	Rows     []PartRow
	Selected int
	Now      time.Time
}

type PartRow struct {
	Line    string
	State   string
	Started time.Time
}

const maxVisiblePartRows = 4

func PartRows(f Frame, s PartRowsState) []string {
	n := len(s.Rows)
	if n == 0 {
		return nil
	}
	c, t := f.Copy.WorkParts, f.Theme
	running, done, failed, stopped := countPartStates(s.Rows)
	allDone := running == 0 && failed == 0 && stopped == 0 && done == n
	endedWithIssues := running == 0 && !allDone
	if f.Size == Tiny {
		return partRowsTiny(f, s, allDone, endedWithIssues, done, failed, stopped)
	}

	w := min(f.Prose, max(12, f.Width-2))
	if allDone {
		summary := formatCount(c.AllDone, n)
		return []string{"  " + t.OK.Bold(true).Render("✓ ") + t.Ink.Render(fit(summary, max(1, w-4)))}
	}

	heading := formatCount(c.Heading, n)
	headingLine := "  " + t.Ink.Bold(true).Render(fit(heading, max(1, w-2)))
	if endedWithIssues {
		markStyle := t.Warn
		if failed > 0 {
			markStyle = t.Bad
		}
		heading = c.EndedSummary(done, failed, stopped)
		fitted := fit(heading, max(1, w-4))
		if head, tail, ok := strings.Cut(fitted, " · "); ok {
			headingLine = "  " + markStyle.Bold(true).Render("! ") + t.Ink.Render(head) + t.Dim.Render(" · "+tail)
		} else {
			headingLine = "  " + markStyle.Bold(true).Render("! ") + t.Ink.Render(fitted)
		}
	}
	rows := []string{headingLine}

	limit := min(n, maxVisiblePartRows)
	top := 0
	if s.Selected >= limit && s.Selected < n {
		top = s.Selected - limit + 1
	}
	end := min(n, top+limit)

	if top > 0 {
		rows = append(rows, "    "+t.Faint.Render("↑ "+formatCount(c.MoreAbove, top)))
	}

	stateW := max(
		ansi.StringWidth(c.StateRunning),
		max(ansi.StringWidth(c.StateDone), max(ansi.StringWidth(c.StateFailed), ansi.StringWidth(c.StateStopped))),
	)
	for i := top; i < end; i++ {
		rows = append(rows, renderPartRow(f, s.Rows[i], i == s.Selected, stateW, s.Now, w))
	}
	if rest := n - end; rest > 0 {
		rows = append(rows, "    "+t.Faint.Render("· "+formatCount(c.More, rest)))
	}
	return rows
}

func countPartStates(rows []PartRow) (running, done, failed, stopped int) {
	for _, r := range rows {
		switch r.State {
		case "done":
			done++
		case "failed":
			failed++
		case "stopped":
			stopped++
		default:
			running++
		}
	}
	return
}

func partRowsTiny(f Frame, s PartRowsState, allDone, endedWithIssues bool, done, failed, stopped int) []string {
	c, t := f.Copy.WorkParts, f.Theme
	n := len(s.Rows)
	if allDone {
		return []string{t.OK.Render("✓ ") + t.Dim.Render(fit(formatCount(c.TinyAllDone, n), max(1, f.Width-2)))}
	}
	if endedWithIssues {
		markStyle := t.Warn
		if failed > 0 {
			markStyle = t.Bad
		}
		var counts []string
		if done > 0 {
			counts = append(counts, formatCount(c.CountDone, done))
		}
		if failed > 0 {
			counts = append(counts, formatCount(c.CountFailed, failed))
		}
		if stopped > 0 {
			counts = append(counts, formatCount(c.CountStopped, stopped))
		}
		summary := c.TinyEnded
		if len(counts) > 0 {
			summary += " (" + joinMiddleDot(counts) + ")"
		}
		return []string{markStyle.Render("! ") + t.Dim.Render(fit(summary, max(1, f.Width-2)))}
	}
	line := formatCount(c.TinyRunning, n)
	if s.Selected >= 0 && s.Selected < n {
		hint := " · " + f.Copy.Evidence.Details
		if ansi.StringWidth(line+hint)+2 <= f.Width {
			line += hint
		}
	}
	return []string{t.Accent.Render(RunningMark(f.Spin, t.Motion)+" ") + t.Dim.Render(fit(line, max(1, f.Width-2)))}
}

func renderPartRow(f Frame, row PartRow, selected bool, stateW int, now time.Time, width int) string {
	c, t := f.Copy.WorkParts, f.Theme
	glyph, stateStyle := partStateGlyphStyle(row.State, f.Spin, t)
	stateText := c.StateLabel(row.State)
	padState := strings.Repeat(" ", max(0, stateW-ansi.StringWidth(stateText)))

	line := oneLine(row.Line)
	if line == "" {
		line = c.Untitled
	}

	var tailPlain string
	var tailStyled string
	if row.State == "running" && !row.Started.IsZero() && !now.IsZero() {
		if sec := int(now.Sub(row.Started).Seconds()); sec >= 3 {
			el := " · " + f.Copy.Footer.Elapsed(sec)
			tailPlain += el
			tailStyled += t.Faint.Render(el)
		}
	}
	if selected {
		details := " · " + f.Copy.Evidence.Details
		tailPlain += details
		tailStyled += t.Faint.Render(" · ") + t.Info.Render(f.Copy.Evidence.Details)
	}

	prefixW := stateW + 6
	avail := max(6, width-prefixW-ansi.StringWidth(tailPlain))
	textStyle := t.Ink
	if row.State == "done" || row.State == "stopped" {
		textStyle = t.Dim
	}
	if selected {
		textStyle = t.Ink.Bold(true)
	}

	lead := "  "
	if selected {
		lead = t.Accent.Bold(true).Render("▸ ")
	}
	content := lead + stateStyle.Render(glyph+" "+stateText) + padState + "  " + textStyle.Render(fit(line, avail)) + tailStyled
	if !selected || !hasSurface(t.Sel) {
		if ansi.StringWidth(content) > width {
			content = ansi.Truncate(content, width, "…")
		}
		return "  " + content
	}
	return "  " + padBarSurface(ansi.Truncate(content, width, "…"), t.Sel, width)
}

func partStateGlyphStyle(state string, spin int, t theme.Theme) (string, lipgloss.Style) {
	switch state {
	case "running":
		return RunningMark(spin, t.Motion), t.Accent
	case "done":
		return "✓", t.OK
	case "failed":
		return "✗", t.Bad
	case "stopped":
		return "○", t.Warn
	default:
		return "·", t.Dim
	}
}
