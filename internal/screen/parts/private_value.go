package parts

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type PrivateValueState struct {
	Host         string
	Purpose      string
	Length       int
	CaretFromEnd int
}

func PrivateValueCard(f Frame, s PrivateValueState) []string {
	c, t := f.Copy.PrivateValue, f.Theme
	host := privateValueClean(s.Host)
	purpose := privateValueClean(s.Purpose)
	title := c.TitleFallback
	if host != "" {
		title = fmt.Sprintf(c.Title, host)
	}
	length := max(0, s.Length)
	fromEnd := max(0, min(length, s.CaretFromEnd))
	caret := length - fromEnd

	if f.Size == Tiny {
		return privateValueTiny(f, title, length, caret)
	}

	w := max(12, f.Block-4)
	var body []string
	if purpose != "" {
		for _, line := range helpWrapLines(purpose, w) {
			body = append(body, t.Ink.Inherit(t.Band).Render(line))
		}
	}
	if host != "" {
		body = append(body, privateValueHostRow(c.HostLabel, host, w, t.Dim.Inherit(t.Band), t.Info.Inherit(t.Band), t.Band))
	}
	if len(body) > 0 {
		body = append(body, "")
	}

	fieldIdx := len(body)
	fieldRow, _ := privateValueFieldRow(f, length, caret, w, true)
	body = append(body, fieldRow)
	body = append(body, "")
	for _, line := range helpWrapLines(c.Promise, w) {
		body = append(body, t.Dim.Inherit(t.Band).Render(line))
	}

	cancel := f.EscHint(c.SkipKey)
	useStyle := t.Dim.Inherit(t.Band)
	if length > 0 {
		useStyle = t.Ink.Bold(true).Inherit(t.Band)
	}
	hint := useStyle.Render(c.UseKey) + t.Faint.Inherit(t.Band).Render(" · ") + t.Dim.Inherit(t.Band).Render(cancel)

	maxH := len(body) + 4
	if f.Height > 0 {
		maxH = max(8, min(max(8, f.Height-5), maxH))
	}
	rows, _ := f.Card(title, c.Badge, hint, body, fieldIdx, maxH, t.Accent)
	return rows
}

func PrivateValueFieldCursor(f Frame, s PrivateValueState) (x, y int) {
	host := privateValueClean(s.Host)
	purpose := privateValueClean(s.Purpose)
	length := max(0, s.Length)
	fromEnd := max(0, min(length, s.CaretFromEnd))
	caret := length - fromEnd

	if f.Size == Tiny {
		_, col := privateValueFieldRow(f, length, caret, max(4, f.Width), false)
		return min(max(0, f.Width-1), col), 1
	}

	w := max(12, f.Block-4)
	bodyBefore := 0
	if purpose != "" {
		bodyBefore += len(helpWrapLines(purpose, w))
	}
	if host != "" {
		bodyBefore++
	}
	if bodyBefore > 0 {
		bodyBefore++
	}
	_, col := privateValueFieldRow(f, length, caret, w, true)
	return 4 + col, 1 + bodyBefore
}

func privateValueClean(raw string) string {
	return strings.Join(strings.Fields(oneLine(raw)), " ")
}

func privateValueHostRow(label, host string, w int, labelStyle, hostStyle, surface lipgloss.Style) string {
	lw := ansi.StringWidth(label)
	room := max(6, w-lw-2)
	return labelStyle.Render(label) + surface.Render("  ") + hostStyle.Render(FitText(host, room))
}

func privateValueFieldRow(f Frame, length, caret, width int, boxed bool) (row string, caretCol int) {
	c, t := f.Copy.PrivateValue, f.Theme
	promptStyle := t.Accent.Bold(true)
	dotStyle := t.Ink
	caretStyle := t.Accent.Bold(true)
	faintStyle := t.Faint
	var padStyle lipgloss.Style
	if boxed {
		promptStyle = promptStyle.Inherit(t.Sel)
		dotStyle = dotStyle.Inherit(t.Sel)
		caretStyle = caretStyle.Inherit(t.Sel)
		faintStyle = faintStyle.Inherit(t.Sel)
		padStyle = t.Sel
	}

	avail := max(2, width-2)
	var b strings.Builder
	b.WriteString(promptStyle.Render("› "))
	used := 2
	if length == 0 {
		b.WriteString(caretStyle.Render("▏"))
		used++
		caretCol = 2
		if ph := FitText(c.Placeholder, max(0, avail-1)); ph != "" {
			b.WriteString(faintStyle.Render(ph))
			used += ansi.StringWidth(ph)
		}
	} else {
		leftDots, rightDots, clipL, clipR := privateValueWindow(length, caret, avail)
		if clipL {
			b.WriteString(faintStyle.Render("…"))
			used++
		}
		if leftDots > 0 {
			b.WriteString(dotStyle.Render(strings.Repeat("•", leftDots)))
			used += leftDots
		}
		caretCol = used
		b.WriteString(caretStyle.Render("▏"))
		used++
		if rightDots > 0 {
			b.WriteString(dotStyle.Render(strings.Repeat("•", rightDots)))
			used += rightDots
		}
		if clipR {
			b.WriteString(faintStyle.Render("…"))
			used++
		}
	}
	if boxed && used < width {
		b.WriteString(padStyle.Render(strings.Repeat(" ", width-used)))
	}
	return b.String(), caretCol
}

func privateValueWindow(length, caret, avail int) (leftDots, rightDots int, clippedLeft, clippedRight bool) {
	if avail <= 1 {
		return 0, 0, false, false
	}
	if length <= avail-1 {
		return caret, length - caret, false, false
	}
	if caret <= avail-2 {
		return caret, max(0, avail-2-caret), false, true
	}
	if tail := length - caret; tail <= avail-2 {
		return max(0, avail-2-tail), tail, true, false
	}
	budget := max(0, avail-3)
	left := budget / 2
	return left, budget - left, true, true
}

func privateValueTiny(f Frame, title string, length, caret int) []string {
	c, t := f.Copy.PrivateValue, f.Theme
	w := max(4, f.Width)
	row1 := t.Accent.Bold(true).Render(fit(title, w))
	row2, _ := privateValueFieldRow(f, length, caret, w, false)
	keys := c.UseKey + " · " + f.EscHint(c.SkipKey)
	row3 := t.Dim.Render(fit(keys, w))
	return []string{row1, row2, row3}
}
