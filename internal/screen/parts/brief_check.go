package parts

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type BriefRow struct {
	Label string
	Value string
}

const maxBriefRowLines = 2

func ParseBriefLines(prompt string) ([]BriefRow, bool) {
	var rows []BriefRow
	for line := range strings.SplitSeq(prompt, "\n") {
		clean := strings.Join(strings.Fields(oneLine(line)), " ")
		if clean == "" {
			continue
		}
		label, value, ok := strings.Cut(clean, ": ")
		label = strings.TrimSpace(label)
		value = strings.TrimSpace(value)
		if !ok || label == "" || value == "" || ansi.StringWidth(label) > 32 {
			return nil, false
		}
		rows = append(rows, BriefRow{Label: label, Value: value})
	}
	if len(rows) < 2 {
		return nil, false
	}
	return rows, true
}

func BriefCheckRows(f Frame, rows []BriefRow, width int) []string {
	if len(rows) == 0 || width < 8 {
		return nil
	}
	t := f.Theme
	labelStyle := t.Dim.Inherit(t.Band)
	sepStyle := t.Faint.Inherit(t.Band)

	cleaned := make([]BriefRow, 0, len(rows))
	maxLabelW := 0
	for _, r := range rows {
		label := strings.Join(strings.Fields(oneLine(r.Label)), " ")
		value := strings.Join(strings.Fields(oneLine(r.Value)), " ")
		if label == "" && value == "" {
			continue
		}
		cleaned = append(cleaned, BriefRow{Label: label, Value: value})
		maxLabelW = max(maxLabelW, ansi.StringWidth(label))
	}
	if len(cleaned) == 0 {
		return nil
	}

	aligned := maxLabelW > 0 && maxLabelW <= width/3 && width-maxLabelW-2 >= 20
	natural := make([]int, len(cleaned))
	bothWays := make([]bool, len(cleaned))
	wayMulti := make([]bool, len(cleaned))
	splitMulti := make([]bool, len(cleaned))
	for i, r := range cleaned {
		firstW, nextW := briefValueWidths(r.Label, maxLabelW, width, aligned)
		natural[i] = len(wrapBriefValue(r.Value, firstW, nextW))
		if !aligned && ansi.StringWidth(r.Label+": ") >= width-12 {
			natural[i]++
		}
		if head, tail, ok := strings.Cut(r.Value, " · "); ok {
			headWay, tailWay := looksLikeBriefWay(head), looksLikeBriefWay(tail)
			if headWay && tailWay {
				bothWays[i] = true
			}
			if headWay || tailWay {
				wayMulti[i] = true
			}
			if ansi.StringWidth(head) > firstW {
				splitMulti[i] = true
			}
		}
	}
	alloc := briefRowBudgets(cleaned, natural, bothWays, wayMulti, splitMulti, f)

	var out []string
	for i, r := range cleaned {
		valStyle := t.Ink.Inherit(t.Band)
		if i == 0 {
			valStyle = t.Ink.Bold(true).Inherit(t.Band)
		}
		if aligned {
			out = append(out, renderBriefAlignedRow(r, maxLabelW, width, alloc[i], labelStyle, valStyle, sepStyle)...)
		} else {
			out = append(out, renderBriefInlineRow(r, width, alloc[i], labelStyle, valStyle, sepStyle)...)
		}
	}
	return out
}

func looksLikeBriefWay(s string) bool {
	return strings.HasSuffix(s, ")") && strings.Contains(s, " (")
}

func briefRowBudgets(rows []BriefRow, natural []int, bothWays, wayMulti, splitMulti []bool, f Frame) []int {
	n := len(rows)
	alloc := make([]int, n)
	for i := range n {
		alloc[i] = 1
	}
	budget := max(n, 10)
	if f.Height > 0 {
		budget = max(n, f.Height-14)
	}
	spare := max(0, budget-n)
	grant := func(i int) {
		if spare > 0 && alloc[i] < maxBriefRowLines && natural[i] > alloc[i] {
			alloc[i]++
			spare--
		}
	}
	for i := n - 1; i >= 1 && spare > 0; i-- {
		if bothWays[i] {
			grant(i)
		}
	}
	for i := 1; i < n && spare > 0; i++ {
		if wayMulti[i] {
			grant(i)
		}
	}
	if n > 0 {
		grant(0)
	}
	for i := 1; i < n && spare > 0; i++ {
		if splitMulti[i] {
			grant(i)
		}
	}
	for i := 1; i < n && spare > 0; i++ {
		grant(i)
	}
	return alloc
}

func briefValueWidths(label string, maxLabelW, width int, aligned bool) (firstW, nextW int) {
	if aligned {
		w := max(8, width-maxLabelW-2)
		return w, w
	}
	pw := ansi.StringWidth(label + ": ")
	if pw >= width-12 {
		w := max(1, width-2)
		return w, w
	}
	return max(8, width-pw), max(8, width-2)
}

func briefTrim(s string, w int) string {
	if ansi.StringWidth(s) <= w {
		return s
	}
	if w < 1 {
		return ""
	}
	cut := ansi.Truncate(s, w-1, "")
	if rest, ok := strings.CutPrefix(s, cut); ok && rest != "" && rest[0] != ' ' {
		if i := strings.LastIndexByte(cut, ' '); i > 0 && ansi.StringWidth(cut[:i]) >= w/2 {
			cut = cut[:i]
		}
	}
	prefix := strings.TrimRight(cut, " ,.;:·(")
	return prefix + "…"
}

func wrapBriefValue(value string, firstW, nextW int) []string {
	if value == "" {
		return nil
	}
	if firstW == nextW {
		return helpWrapLines(value, firstW)
	}
	if ansi.StringWidth(value) <= firstW {
		return []string{value}
	}
	first := helpWrapLines(value, firstW)
	if len(first) == 0 {
		return nil
	}
	rest, ok := strings.CutPrefix(value, first[0])
	if !ok {
		rest = strings.Join(first[1:], " ")
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return first[:1]
	}
	return append([]string{first[0]}, helpWrapLines(rest, nextW)...)
}

func fitBriefValueLines(value string, firstW, nextW, maxLines int) []string {
	wrapped := wrapBriefValue(value, firstW, nextW)
	if len(wrapped) <= 1 {
		return wrapped
	}
	if maxLines <= 1 {
		return []string{briefTrim(value, firstW)}
	}
	head, tail, hasSplit := strings.Cut(value, " · ")
	isWay := hasSplit && (looksLikeBriefWay(head) || looksLikeBriefWay(tail))
	tailW := max(4, nextW-2)
	if len(wrapped) <= maxLines {
		if isWay && ansi.StringWidth(head) <= firstW && ansi.StringWidth(tail) <= tailW {
			return []string{head, "· " + tail}
		}
		return wrapped
	}
	if hasSplit && (isWay || ansi.StringWidth(head) > firstW) {
		return []string{
			briefTrim(head, firstW),
			"· " + briefTrim(tail, tailW),
		}
	}
	rest, ok := strings.CutPrefix(value, wrapped[0])
	if !ok {
		rest = strings.Join(wrapped[1:], " ")
	}
	return []string{wrapped[0], briefTrim(strings.TrimSpace(rest), nextW)}
}

func renderBriefAlignedRow(r BriefRow, labelW, width, maxLines int, labelStyle, valStyle, sepStyle lipgloss.Style) []string {
	valW := max(8, width-labelW-2)
	lines := fitBriefValueLines(r.Value, valW, valW, maxLines)
	if len(lines) == 0 {
		return []string{labelStyle.Render(r.Label)}
	}
	pad := strings.Repeat(" ", max(0, labelW-ansi.StringWidth(r.Label))+2)
	indent := strings.Repeat(" ", labelW+2)
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		styledVal := renderBriefValue(line, valStyle, sepStyle)
		if i == 0 {
			out = append(out, labelStyle.Render(r.Label)+pad+styledVal)
		} else {
			out = append(out, indent+styledVal)
		}
	}
	return out
}

func renderBriefInlineRow(r BriefRow, width, maxLines int, labelStyle, valStyle, sepStyle lipgloss.Style) []string {
	prefix := r.Label + ": "
	pw := ansi.StringWidth(prefix)
	if pw >= width-12 {
		valW := max(1, width-2)
		if maxLines <= 1 {
			room := width - pw
			if room >= 6 {
				return []string{labelStyle.Render(prefix) + renderBriefValue(briefTrim(r.Value, room), valStyle, sepStyle)}
			}
			return []string{labelStyle.Render(briefTrim(r.Label, width))}
		}
		out := []string{labelStyle.Render(fit(r.Label, width))}
		for _, line := range fitBriefValueLines(r.Value, valW, valW, maxLines-1) {
			out = append(out, "  "+renderBriefValue(line, valStyle, sepStyle))
		}
		return out
	}
	firstW, nextW := max(8, width-pw), max(8, width-2)
	lines := fitBriefValueLines(r.Value, firstW, nextW, maxLines)
	if len(lines) == 0 {
		return []string{labelStyle.Render(r.Label)}
	}
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		styledVal := renderBriefValue(line, valStyle, sepStyle)
		if i == 0 {
			out = append(out, labelStyle.Render(prefix)+styledVal)
		} else {
			out = append(out, "  "+styledVal)
		}
	}
	return out
}

func renderBriefValue(text string, valStyle, sepStyle lipgloss.Style) string {
	lead := ""
	if rest, ok := strings.CutPrefix(text, "· "); ok {
		lead = sepStyle.Render("· ")
		text = rest
	}
	if !strings.Contains(text, " · ") {
		return lead + valStyle.Render(text)
	}
	parts := strings.Split(text, " · ")
	var b strings.Builder
	b.WriteString(lead)
	for i, part := range parts {
		if i > 0 {
			b.WriteString(sepStyle.Render(" · "))
		}
		b.WriteString(valStyle.Render(part))
	}
	return b.String()
}
