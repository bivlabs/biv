package parts

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/x/ansi"
)

func renderMatchedSnippet(raw string, start, end, maxWidth int, textStyle lipgloss.Style, t theme.Theme) string {
	clean, s, e := sanitizeWithSpan(raw, start, end)
	if clean == "" {
		return ""
	}
	if e <= s {
		return textStyle.Render(fit(clean, maxWidth))
	}

	before, hit, after := clean[:s], clean[s:e], clean[e:]
	colored := hasSurface(t.Hit)
	hitDecoratorW := 0
	if !colored {
		hitDecoratorW = 2
	}
	renderHit := func(str string) string {
		if colored {
			return t.Hit.Bold(true).Render(str)
		}
		return lipgloss.NewStyle().Bold(true).Render("[" + str + "]")
	}

	hitW := ansi.StringWidth(hit) + hitDecoratorW
	if hitW >= maxWidth {
		trimmed := fit(hit, max(1, maxWidth-hitDecoratorW))
		return renderHit(trimmed)
	}

	rem := maxWidth - hitW
	beforeW := ansi.StringWidth(before)
	afterW := ansi.StringWidth(after)

	if beforeW+afterW <= rem {
		var b strings.Builder
		if before != "" {
			b.WriteString(textStyle.Render(before))
		}
		b.WriteString(renderHit(hit))
		if after != "" {
			b.WriteString(textStyle.Render(after))
		}
		return b.String()
	}

	leftBudget := rem / 3
	if afterW < rem-leftBudget {
		leftBudget = rem - afterW
	}
	rightBudget := rem - min(beforeW, leftBudget)
	if beforeW < leftBudget {
		leftBudget = beforeW
		rightBudget = rem - leftBudget
	}

	shownBefore := before
	if beforeW > leftBudget {
		if leftBudget <= 0 {
			shownBefore = ""
		} else {
			shownBefore = suffix(before, leftBudget)
		}
	}
	shownAfter := after
	if afterW > rightBudget {
		if rightBudget <= 0 {
			shownAfter = ""
		} else {
			shownAfter = fit(after, rightBudget)
		}
	}

	var b strings.Builder
	if shownBefore != "" {
		b.WriteString(textStyle.Render(shownBefore))
	}
	b.WriteString(renderHit(hit))
	if shownAfter != "" {
		b.WriteString(textStyle.Render(shownAfter))
	}
	return b.String()
}

func sanitizeWithSpan(raw string, start, end int) (string, int, int) {
	if strings.ContainsRune(raw, '\x1b') {
		raw = ansi.Strip(raw)
	}
	start = clampUTF8Boundary(raw, start)
	end = clampUTF8Boundary(raw, end)
	if end < start {
		end = start
	}
	var b strings.Builder
	b.Grow(len(raw))
	mappedStart, mappedEnd := -1, -1
	for idx, r := range raw {
		if idx == start {
			mappedStart = b.Len()
		}
		if idx == end {
			mappedEnd = b.Len()
		}
		if unicode.IsControl(r) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	if mappedStart < 0 {
		mappedStart = b.Len()
	}
	if mappedEnd < 0 {
		mappedEnd = b.Len()
	}
	return b.String(), mappedStart, mappedEnd
}

func cleanInlineText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, ansi.Strip(s))
}

func clampUTF8Boundary(s string, pos int) int {
	if pos <= 0 {
		return 0
	}
	if pos >= len(s) {
		return len(s)
	}
	for pos > 0 && !utf8.RuneStart(s[pos]) {
		pos--
	}
	return pos
}

func windowQueryAroundCaret(q string, caret, avail int) (shown string, caretCell int) {
	if ansi.StringWidth(q) <= avail {
		return q, ansi.StringWidth(q[:caret])
	}
	before := q[:caret]
	after := q[caret:]
	leftBudget := min(ansi.StringWidth(before), max(1, avail*2/3))
	rightBudget := avail - leftBudget
	if ansi.StringWidth(after) < rightBudget {
		leftBudget = min(ansi.StringWidth(before), avail-ansi.StringWidth(after))
		rightBudget = avail - leftBudget
	}
	shownBefore := before
	if ansi.StringWidth(before) > leftBudget {
		shownBefore = suffix(before, leftBudget)
	}
	shownAfter := after
	if ansi.StringWidth(after) > rightBudget {
		shownAfter = fit(after, rightBudget)
	}
	return shownBefore + shownAfter, ansi.StringWidth(shownBefore)
}
