package parts

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type NextState struct {
	Items   []string
	Waiting string
}

const maxVisibleNextItems = 3

func NextRows(f Frame, s NextState) []string {
	n := len(s.Items)
	if n == 0 {
		return nil
	}
	c, t := f.Copy.Next, f.Theme
	if f.Size == Tiny {
		return nextRowsTiny(f, s)
	}

	w := min(f.Block, max(1, f.Width-2))
	var rows []string
	if line := NextWaitingLine(f, s.Waiting, n); line != "" {
		rows = append(rows, line)
	}

	limit := min(n, maxVisibleNextItems)
	for i := 0; i < limit; i++ {
		text := nextFirstLine(s.Items[i], c.Untitled)
		if i == 0 {
			mark, markStyle := "↳ ", t.Accent
			tag := c.NextUp + " "
			textStyle := t.Ink
			if s.Waiting != "" {
				mark, markStyle = "· ", t.Warn
				tag = c.WaitingTag + " "
				textStyle = t.Dim
			}
			prefixW := 2 + ansi.StringWidth(mark) + ansi.StringWidth(tag)
			avail := max(4, w-prefixW+2)
			rows = append(rows, "  "+markStyle.Render(mark)+t.Dim.Render(tag)+textStyle.Render(fit(text, avail)))
		} else {
			avail := max(4, w-4)
			rows = append(rows, "    "+t.Faint.Render("· ")+t.Dim.Render(fit(text, avail)))
		}
	}
	if rest := n - limit; rest > 0 {
		avail := max(4, w-4)
		rows = append(rows, "    "+t.Faint.Render("· "+fit(formatCount(c.MoreSaved, rest), avail)))
	}
	return rows
}

func nextRowsTiny(f Frame, s NextState) []string {
	c, t := f.Copy.Next, f.Theme
	n := len(s.Items)
	if s.Waiting != "" {
		return []string{t.Warn.Render(fit("! "+formatCount(c.TinyWaiting, n), f.Width))}
	}
	first := nextFirstLine(s.Items[0], c.Untitled)
	label := fmt.Sprintf(c.TinyNextOne, first)
	if n > 1 {
		label = fmt.Sprintf(c.TinyNextMany, n, first)
	}
	return []string{t.Accent.Render("↳ ") + t.Dim.Render(fit(label, max(1, f.Width-2)))}
}

func NextWaitingLine(f Frame, reason string, count int) string {
	c, t := f.Copy.Next, f.Theme
	msg := c.WaitingMessage(reason, count)
	if msg == "" {
		return ""
	}
	markStyle := t.Warn
	mark := "! "
	if reason == "needs_answer" {
		markStyle = t.Info
		mark = "· "
	}
	if f.Size == Tiny {
		return markStyle.Render(mark) + t.Dim.Render(fit(msg, max(1, f.Width-2)))
	}
	w := min(f.Block, max(1, f.Width-2))
	return "  " + markStyle.Render(mark) + t.Dim.Render(fit(msg, max(1, w-2)))
}

func NextHint(f Frame, working, hasText, hasSaved bool) string {
	c, t := f.Copy.Next, f.Theme
	switch {
	case working && hasText:
		if f.Size == Tiny {
			raw := c.HintKeyEnter + " " + c.TinyHintNow + " · " + c.HintKeyTab + " " + c.TinyHintNext
			return t.Dim.Render(fit(raw, f.Width))
		}
		left := t.Ink.Bold(true).Render(c.HintKeyEnter) + t.Dim.Render(" "+c.HintTellNow)
		sep := t.Faint.Render("  ·  ")
		right := t.Accent.Bold(true).Render(c.HintKeyTab) + t.Dim.Render(" "+c.HintSaveNext)
		line := "  " + left + sep + right
		if ansi.StringWidth(line) > f.Width {
			sep = t.Faint.Render(" · ")
			line = "  " + left + sep + right
		}
		return ansi.Truncate(line, f.Width, "…")
	case !hasText && hasSaved:
		if f.Size == Tiny {
			raw := c.HintKeyTab + " " + c.TinyHintEditLast
			return t.Dim.Render(fit(raw, f.Width))
		}
		line := "  " + t.Accent.Bold(true).Render(c.HintKeyTab) + t.Dim.Render(" "+c.HintEditLast)
		return ansi.Truncate(line, f.Width, "…")
	default:
		return ""
	}
}

func NextStartedLine(f Frame) string {
	c, t := f.Copy.Next, f.Theme
	if f.Size == Tiny {
		return t.Faint.Render("· ") + t.Dim.Render(fit(c.Started, max(1, f.Width-2)))
	}
	w := min(f.Prose, f.Width)
	return "  " + t.Faint.Render("· ") + t.Dim.Render(fit(c.Started, max(1, w-4)))
}

func NextDraftRestoredLine(f Frame, count int) string {
	if count <= 0 {
		return ""
	}
	c, t := f.Copy.Next, f.Theme
	msg := formatCount(c.Restored, count)
	if f.Size == Tiny {
		return t.Info.Render("· ") + t.Dim.Render(fit(msg, max(1, f.Width-2)))
	}
	w := min(f.Prose, f.Width)
	return "  " + t.Info.Render("· ") + t.Dim.Render(fit(msg, max(1, w-4)))
}

func nextFirstLine(s, fallback string) string {
	for _, raw := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if clean := oneLine(raw); clean != "" {
			return clean
		}
	}
	return fallback
}
