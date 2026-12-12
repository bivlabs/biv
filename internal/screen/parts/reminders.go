package parts

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/x/ansi"
)

type ReminderOutcome string

const (
	ReminderHeld   ReminderOutcome = "held"
	ReminderFailed ReminderOutcome = "failed"
	ReminderNotRun ReminderOutcome = "not_run"
	ReminderLate   ReminderOutcome = "late"
	ReminderRan    ReminderOutcome = "ran"
)

type ReminderNotRunReason string

const (
	ReminderReasonNotAllowed ReminderNotRunReason = "not_allowed"
	ReminderReasonSignIn     ReminderNotRunReason = "sign_in"
	ReminderReasonError      ReminderNotRunReason = "error"
)

type ReminderNoteItem struct {
	Text           string
	Due            time.Time
	Outcome        ReminderOutcome
	Missed         int
	Reason         ReminderNotRunReason
	Repeats        int
	RecoveredAfter int
}

type ReminderNoteState struct {
	Items []ReminderNoteItem
	Now   time.Time
}

const maxVisibleReminderItems = 4

func ReminderNote(f Frame, s ReminderNoteState) []string {
	if len(s.Items) == 0 {
		return nil
	}
	ordered := sortReminderItems(s.Items)
	heldCount, failedCount, notRunCount := countReminderAttention(ordered)
	if f.Size == Tiny {
		return reminderNoteTiny(f, len(ordered), heldCount, failedCount, notRunCount)
	}

	c, t := f.Copy.Reminders, f.Theme
	w := min(f.Prose, max(12, f.Width-2))

	heading := formatCount(c.Heading, len(ordered))
	rows := []string{"  " + t.Info.Render("· ") + t.Ink.Bold(true).Render(fit(heading, max(1, w-4)))}

	visible := ordered[:min(len(ordered), maxVisibleReminderItems)]
	dueTexts := make([]string, len(visible))
	stateW := 0
	for i, it := range visible {
		glyph, _ := reminderMarkStyle(it.Outcome, t)
		stateW = max(stateW, ansi.StringWidth(glyph+" "+reminderOutcomeLabel(it.Outcome, c)))
		dueTexts[i] = formatReminderDue(it.Due, s.Now, f.Copy.Time)
	}

	detailW := max(1, w-6)
	for i, it := range visible {
		rows = append(rows, renderReminderRow(f, it, dueTexts[i], stateW, w))
		for _, detail := range reminderDetailLines(it, c, detailW) {
			rows = append(rows, "      "+t.Faint.Render(fitTrim(detail, detailW)))
		}
	}

	if rest := len(ordered) - len(visible); rest > 0 {
		rows = append(rows, "    "+t.Faint.Render("· "+formatCount(c.More, rest)))
	}
	if heldCount > 0 {
		rows = append(rows, "    "+t.Warn.Render("→ ")+t.Dim.Render(fit(c.ApprovalHint, max(1, w-6))))
	}
	return rows
}

func sortReminderItems(items []ReminderNoteItem) []ReminderNoteItem {
	out := slices.Clone(items)
	slices.SortStableFunc(out, func(a, b ReminderNoteItem) int {
		return cmp.Compare(reminderPriority(a.Outcome), reminderPriority(b.Outcome))
	})
	return out
}

func reminderPriority(o ReminderOutcome) int {
	switch o {
	case ReminderHeld:
		return 0
	case ReminderFailed:
		return 1
	case ReminderNotRun:
		return 2
	case ReminderLate:
		return 3
	default:
		return 4
	}
}

func countReminderAttention(items []ReminderNoteItem) (held, failed, notRun int) {
	for _, it := range items {
		switch it.Outcome {
		case ReminderHeld:
			held++
		case ReminderFailed:
			failed++
		case ReminderNotRun:
			notRun++
		}
	}
	return
}

func renderReminderRow(f Frame, it ReminderNoteItem, due string, stateW, width int) string {
	c, t := f.Copy.Reminders, f.Theme
	glyph, markStyle := reminderMarkStyle(it.Outcome, t)
	markText := glyph + " " + reminderOutcomeLabel(it.Outcome, c)
	padState := strings.Repeat(" ", max(0, stateW-ansi.StringWidth(markText)))

	text := oneLine(it.Text)
	if text == "" {
		text = c.Untitled
	}
	textStyle := t.Dim
	if it.Outcome == ReminderHeld || it.Outcome == ReminderFailed || it.Outcome == ReminderNotRun {
		textStyle = t.Ink
	}

	tailPlain, tailStyled := "", ""
	if due != "" {
		tailPlain = " · " + due
		tailStyled = t.Faint.Render(tailPlain)
	}
	avail := max(6, width-4-stateW-2-ansi.StringWidth(tailPlain))
	row := "    " + markStyle.Render(markText) + padState + "  " + textStyle.Render(fitTrim(text, avail)) + tailStyled
	if ansi.StringWidth(row) > width {
		return ansi.Truncate(row, width, "…")
	}
	return row
}

func fitTrim(s string, w int) string {
	if ansi.StringWidth(s) <= w {
		return s
	}
	if w < 1 {
		return ""
	}
	prefix := strings.TrimRight(ansi.Truncate(s, w-1, ""), " ,.;:")
	return prefix + "…"
}

func reminderMarkStyle(o ReminderOutcome, t theme.Theme) (string, lipgloss.Style) {
	switch o {
	case ReminderHeld:
		return "!", t.Warn
	case ReminderFailed, ReminderNotRun:
		return "✗", t.Bad
	case ReminderLate:
		return "·", t.Info
	default:
		return "✓", t.OK
	}
}

func reminderOutcomeLabel(o ReminderOutcome, c ReminderLabels) string {
	switch o {
	case ReminderHeld:
		return c.StateHeld
	case ReminderFailed:
		return c.StateFailed
	case ReminderNotRun:
		return c.StateNotRun
	case ReminderLate:
		return c.StateLate
	default:
		return c.StateRan
	}
}

func reminderDetailLines(it ReminderNoteItem, c ReminderLabels, width int) []string {
	var parts []string
	switch it.Outcome {
	case ReminderFailed:
		if it.Repeats >= 2 {
			parts = append(parts, formatCount(c.RepeatedFailure, it.Repeats))
		}
		parts = append(parts, reminderFailureReason(it.Reason, c, true))
	case ReminderNotRun:
		if it.Repeats >= 2 {
			parts = append(parts, formatCount(c.RepeatedFailure, it.Repeats))
		}
		parts = append(parts, reminderFailureReason(it.Reason, c, false))
	case ReminderLate:
		if it.RecoveredAfter >= 1 {
			parts = append(parts, formatCount(c.Recovered, it.RecoveredAfter))
		}
		if it.Missed > 1 {
			parts = append(parts, formatCount(c.LateCovered, it.Missed))
		}
	case ReminderRan:
		if it.RecoveredAfter >= 1 {
			parts = append(parts, formatCount(c.Recovered, it.RecoveredAfter))
		}
	}
	if len(parts) <= 1 {
		return parts
	}
	joined := strings.TrimSuffix(parts[0], ".") + " · " + parts[1]
	if ansi.StringWidth(joined) <= width {
		return []string{joined}
	}
	return parts
}

func reminderFailureReason(reason ReminderNotRunReason, c ReminderLabels, started bool) string {
	switch reason {
	case ReminderReasonNotAllowed:
		return c.ReasonNotAllowed
	case ReminderReasonSignIn:
		return c.ReasonSignIn
	default:
		if started {
			return c.ReasonFailedError
		}
		return c.ReasonError
	}
}

func formatReminderDue(due, now time.Time, c TimeLabels) string {
	if due.IsZero() {
		return ""
	}
	at := due
	if !now.IsZero() {
		at = due.In(now.Location())
		ny, nm, nd := now.Date()
		ay, am, ad := at.Date()
		if ny == ay && nm == am && nd == ad {
			return at.Format("15:04")
		}
		yy, ym, yd := now.AddDate(0, 0, -1).Date()
		if yy == ay && ym == am && yd == ad {
			return c.Yesterday + " " + at.Format("15:04")
		}
		if ny != ay {
			if c.Korean {
				return fmt.Sprintf("%d.%02d.%02d %s", ay, int(am), ad, at.Format("15:04"))
			}
			return at.Format("Jan 2, 2006 15:04")
		}
	}
	if c.Korean {
		return fmt.Sprintf("%d월 %d일 %s", int(at.Month()), at.Day(), at.Format("15:04"))
	}
	return at.Format("Jan 2 15:04")
}

func reminderNoteTiny(f Frame, total, held, failed, notRun int) []string {
	c, t := f.Copy.Reminders, f.Theme
	inner := max(1, f.Width-2)
	switch {
	case held > 0:
		summary := formatCount(c.TinyHeld, held)
		if total > held {
			summary = formatCount(c.TinyCount, total) + " · " + formatCount(c.TinyHeldTag, held)
		}
		if failed > 0 {
			summary += " · " + formatCount(c.TinyFailedTag, failed)
		}
		row1 := t.Warn.Render("! ") + t.Dim.Render(fitTrim(summary, inner))
		row2 := t.Warn.Render("→ ") + t.Dim.Render(fitTrim(c.ApprovalHint, inner))
		return []string{row1, row2}
	case failed > 0 && notRun > 0:
		summary := formatCount(c.TinyCount, total) + " · " + formatCount(c.TinyFailedTag, failed) + " · " + formatCount(c.TinyNotRunTag, notRun)
		return []string{t.Bad.Render("✗ ") + t.Dim.Render(fitTrim(summary, inner))}
	case failed > 0:
		summary := formatCount(c.TinyFailed, failed)
		if total > failed {
			summary = formatCount(c.TinyCount, total) + " · " + formatCount(c.TinyFailedTag, failed)
		}
		return []string{t.Bad.Render("✗ ") + t.Dim.Render(fitTrim(summary, inner))}
	case notRun > 0:
		summary := formatCount(c.TinyNotRun, notRun)
		if total > notRun {
			summary = formatCount(c.TinyCount, total) + " · " + formatCount(c.TinyNotRunTag, notRun)
		}
		return []string{t.Bad.Render("✗ ") + t.Dim.Render(fitTrim(summary, inner))}
	default:
		return []string{t.Info.Render("· ") + t.Dim.Render(fitTrim(formatCount(c.TinySummary, total), inner))}
	}
}
