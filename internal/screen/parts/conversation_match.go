package parts

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type ConversationMatch struct {
	Role    string
	At      time.Time
	Now     time.Time
	Excerpt string
	Query   string
}

func ConversationMatchLine(f Frame, m ConversationMatch) string {
	if f.Size == Tiny || f.Block < 16 {
		return ""
	}
	clean := strings.Join(strings.Fields(oneLine(m.Excerpt)), " ")
	if clean == "" {
		return ""
	}

	t := f.Theme
	w := f.Block - 4
	inner := max(8, w-4)

	whoLabel, whoStyle := conversationMatchSpeaker(f, m.Role)
	when := formatListMatchTime(m.At, m.Now, f.Copy.MemoryList)

	const minSnippet = 16
	prefixWidth := func(who, at string) int {
		pw := 0
		if who != "" {
			pw += ansi.StringWidth(who)
		}
		if at != "" {
			if pw > 0 {
				pw += 3
			}
			pw += ansi.StringWidth(at)
		}
		if pw > 0 {
			pw += 3
		}
		return pw
	}
	if when != "" && inner-prefixWidth(whoLabel, when)-2 < minSnippet {
		when = ""
	}
	if whoLabel != "" && inner-prefixWidth(whoLabel, "")-2 < 8 {
		whoLabel = ""
	}

	dim := t.Dim.Inherit(t.Band)
	faint := t.Faint.Inherit(t.Band)
	sep := faint.Render(" · ")

	var prefix string
	if whoLabel != "" {
		prefix = whoStyle.Render(whoLabel)
	}
	if when != "" {
		if prefix != "" {
			prefix += sep
		}
		prefix += faint.Render(when)
	}
	if prefix != "" {
		prefix += sep
	}

	snippetW := max(4, inner-prefixWidth(whoLabel, when)-2)
	start, end := findQuerySpan(clean, m.Query)
	windowed, ws, we := snapConversationSnippet(clean, start, end, snippetW, hasSurface(t.Hit))
	snippet := renderMatchedSnippet(windowed, ws, we, snippetW, dim, t)
	line := "    " + prefix + faint.Render("“") + snippet + faint.Render("”")
	if ansi.StringWidth(line) > w {
		return ansi.Truncate(line, w, "…")
	}
	return line
}

func conversationMatchSpeaker(f Frame, role string) (string, lipgloss.Style) {
	c, t := f.Copy.Find, f.Theme
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "user", "you":
		return c.WhoYou, t.Accent.Inherit(t.Band)
	case "assistant", "biv":
		return c.WhoBiv, t.Info.Inherit(t.Band)
	default:
		return "", t.Dim.Inherit(t.Band)
	}
}

func formatListMatchTime(at, now time.Time, c MemoryListLabels) string {
	if at.IsZero() {
		return ""
	}
	if !now.IsZero() {
		at = at.In(now.Location())
		switch at.Format(time.DateOnly) {
		case now.Format(time.DateOnly):
			return c.Today + " " + at.Format("15:04")
		case now.AddDate(0, 0, -1).Format(time.DateOnly):
			return c.Yesterday + " " + at.Format("15:04")
		}
	}
	return at.Format("2006-01-02 15:04")
}

func findQuerySpan(clean, query string) (int, int) {
	trimmed := strings.TrimSpace(query)
	if clean == "" || trimmed == "" {
		return 0, 0
	}
	candidates := []string{trimmed}
	if fields := strings.Fields(trimmed); len(fields) > 1 {
		candidates = append(candidates, fields...)
	}

	type runePos struct {
		lower rune
		start int
		end   int
	}
	var src []runePos
	for i, r := range clean {
		src = append(src, runePos{lower: unicode.ToLower(r), start: i, end: i + utf8.RuneLen(r)})
	}

	for _, cand := range candidates {
		needle := []rune(strings.ToLower(cand))
		if len(needle) == 0 || len(needle) > len(src) {
			continue
		}
		for i := 0; i <= len(src)-len(needle); i++ {
			matched := true
			for j, nr := range needle {
				if src[i+j].lower != nr {
					matched = false
					break
				}
			}
			if matched {
				return src[i].start, src[i+len(needle)-1].end
			}
		}
	}
	return 0, 0
}

func snapConversationSnippet(clean string, start, end, maxWidth int, colored bool) (string, int, int) {
	if maxWidth < 2 {
		return clean, start, end
	}
	if end <= start {
		if ansi.StringWidth(clean) <= maxWidth {
			return clean, 0, 0
		}
		return clipRightWord(clean, maxWidth), 0, 0
	}
	decW := 0
	if !colored {
		decW = 2
	}
	before, hit, after := clean[:start], clean[start:end], clean[end:]
	hitW := ansi.StringWidth(hit) + decW
	if hitW >= maxWidth {
		return clean, start, end
	}
	rem := maxWidth - hitW
	beforeW, afterW := ansi.StringWidth(before), ansi.StringWidth(after)
	if beforeW+afterW <= rem {
		return clean, start, end
	}

	leftBudget := rem / 3
	if afterW < rem-leftBudget {
		leftBudget = rem - afterW
	}
	shownBefore := before
	if beforeW > leftBudget {
		switch {
		case leftBudget <= 0:
			shownBefore = ""
		case leftBudget == 1:
			shownBefore = "…"
		default:
			lead := strings.TrimPrefix(suffix(before, leftBudget), "…")
			cutIdx := len(before) - len(lead)
			if cutIdx > 0 && before[cutIdx-1] != ' ' {
				if i := strings.IndexByte(lead, ' '); i >= 0 && i < len(lead)-1 {
					lead = lead[i+1:]
				}
			}
			lead = strings.TrimLeft(lead, " ")
			shownBefore = "…" + lead
		}
	}

	rightBudget := rem - ansi.StringWidth(shownBefore)
	shownAfter := after
	if afterW > rightBudget {
		shownAfter = clipRightWord(after, rightBudget)
	}
	return shownBefore + hit + shownAfter, len(shownBefore), len(shownBefore) + len(hit)
}

func clipRightWord(s string, budget int) string {
	if budget <= 0 {
		return ""
	}
	if ansi.StringWidth(s) <= budget {
		return s
	}
	if budget == 1 {
		return "…"
	}
	raw := ansi.Truncate(s, budget-1, "")
	cutIdx := len(raw)
	if cutIdx < len(s) && s[cutIdx] != ' ' && len(raw) > 0 && raw[len(raw)-1] != ' ' {
		if i := strings.LastIndexByte(raw, ' '); i > 0 {
			candidate := strings.TrimRight(raw[:i], " ,;:")
			if ansi.StringWidth(candidate) >= max(1, (budget-1)/3) {
				raw = candidate
			}
		}
	}
	raw = strings.TrimRight(raw, " ,;:")
	return raw + "…"
}
