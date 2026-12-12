package parts

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/x/ansi"
)

func (f Frame) MemoryUsedLine(count int) string {
	if count <= 0 {
		return ""
	}
	w := min(f.Prose, f.Width)
	if w < 6 {
		return ""
	}
	inner := max(1, w-4)
	short := formatCount(f.Copy.MemoryUsed, count)
	text := short
	if hint := formatCount(f.Copy.MemoryUsedHint, count); hint != "" {
		if full := short + " · " + hint; ansi.StringWidth(full) <= inner {
			text = full
		}
	}
	return "  " + f.Theme.Faint.Render("· ") + f.Theme.Dim.Render(fit(text, inner))
}

func (f Frame) renderMemoryRow(row MemoryRow, selected bool, action int, now time.Time) []string {
	c, t := f.Copy.MemoryList, f.Theme
	listW := f.memoryListWidth()
	textW := max(12, listW-4)

	glyph, originStyle := originGlyphStyle(row.Origin, t)
	if row.Forgotten {
		glyph, originStyle = "◌", t.Faint
	}

	text := oneLine(row.Text)
	if text == "" {
		text = c.UntitledNote
	}
	maxTextLines := 2
	if selected {
		maxTextLines = 4
	}
	textLines := strings.Split(ansi.Wrap(text, textW, ""), "\n")
	if len(textLines) > maxTextLines {
		textLines = textLines[:maxTextLines]
		textLines[maxTextLines-1] = fit(textLines[maxTextLines-1], textW)
	}

	type metaToken struct {
		text  string
		style lipgloss.Style
	}
	var tokens []metaToken
	if row.Forgotten {
		fgStyle := t.Faint
		if selected {
			fgStyle = t.Dim
		}
		tokens = append(tokens, metaToken{c.Forgotten, fgStyle})
		tokens = append(tokens, metaToken{c.OriginLabel(row.Origin), t.Faint})
	} else {
		tokens = append(tokens, metaToken{c.OriginLabel(row.Origin), originStyle})
	}
	if scope := c.ScopeLabel(row.Scope); scope != "" {
		st := t.Dim
		if row.Forgotten {
			st = t.Faint
		}
		tokens = append(tokens, metaToken{scope, st})
	}
	if date := formatMemoryDate(row.Since, now, c); date != "" {
		tokens = append(tokens, metaToken{date, t.Faint})
	}
	if !row.Forgotten {
		if !row.Always {
			tokens = append(tokens, metaToken{c.WhenRelevant, t.Faint})
		}
		if row.Stale {
			tokens = append(tokens, metaToken{c.MayBeOutdated, t.Dim})
		}
	}

	sep := t.Faint.Render(" · ")
	var metaLines []string
	var curStyled strings.Builder
	curWidth := 0
	for _, tok := range tokens {
		tokW := ansi.StringWidth(tok.text)
		if curWidth > 0 && curWidth+3+tokW > textW {
			metaLines = append(metaLines, curStyled.String())
			curStyled.Reset()
			curWidth = 0
		}
		if curWidth > 0 {
			curStyled.WriteString(sep)
			curWidth += 3
		}
		curStyled.WriteString(tok.style.Render(fit(tok.text, textW)))
		curWidth += min(tokW, textW)
	}
	if curWidth > 0 {
		metaLines = append(metaLines, curStyled.String())
	}

	var quotes []string
	for _, q := range row.Evidence {
		if clean := oneLine(q); clean != "" {
			quotes = append(quotes, clean)
		}
	}
	var evidenceLines []string
	if len(quotes) > 0 {
		limit := len(quotes)
		more := 0
		if !selected && limit > 2 {
			limit = 2
			more = len(quotes) - limit
		}
		arrowStyle := t.Info
		if row.Forgotten {
			arrowStyle = t.Faint
		}
		quoteStyle := t.Dim
		if row.Forgotten {
			quoteStyle = t.Faint
		}
		prefixLabel := c.EvidenceLabel + " "
		prefixW := 2 + ansi.StringWidth(prefixLabel)
		for i, q := range quotes[:limit] {
			if i == 0 {
				avail := max(8, textW-prefixW)
				evidenceLines = append(evidenceLines,
					arrowStyle.Render("↳ ")+t.Faint.Render(prefixLabel)+quoteStyle.Render(fitQuoted(q, avail)))
			} else {
				avail := max(8, textW-2)
				evidenceLines = append(evidenceLines,
					"  "+quoteStyle.Render(fitQuoted(q, avail)))
			}
		}
		if more > 0 {
			evidenceLines = append(evidenceLines, "  "+t.Faint.Render(formatCount(c.MoreEvidence, more)))
		}
	}

	staleLine := staleReasonLine(row, textW, c, t)

	var actionLine string
	if selected && action > 0 {
		actionLine = f.renderMemoryActions(row, action)
	}

	textStyle := t.Ink
	if row.Forgotten {
		textStyle = t.Faint
		if selected {
			textStyle = t.Dim
		}
	} else if selected {
		textStyle = t.Ink.Bold(true)
	}

	barTone := t.Accent
	if row.Origin == "worked_out" && !row.Forgotten {
		barTone = t.Info
	} else if row.Forgotten {
		barTone = t.Dim
	}

	formatLine := func(lead, content string, bg lipgloss.Style) string {
		if !selected {
			return "  " + lead + content
		}
		inner := ansi.Truncate(lead+content, listW-2, "…")
		return "  " + paintRowSurface(barTone.Bold(true), bg, inner, listW-2)
	}

	var rows []string
	for i, line := range textLines {
		lead := "  "
		if i == 0 {
			lead = originStyle.Render(glyph) + " "
		}
		if !selected {
			lead = "  " + lead
		}
		rows = append(rows, formatLine(lead, textStyle.Render(line), t.Sel))
	}
	for _, line := range metaLines {
		lead := "    "
		if selected {
			lead = "  "
		}
		rows = append(rows, formatLine(lead, line, t.Band))
	}
	for _, line := range evidenceLines {
		lead := "    "
		if selected {
			lead = "  "
		}
		rows = append(rows, formatLine(lead, line, t.Band))
	}
	if staleLine != "" {
		lead := "    "
		if selected {
			lead = "  "
		}
		rows = append(rows, formatLine(lead, staleLine, t.Band))
	}
	if actionLine != "" {
		rows = append(rows, formatLine("  ", actionLine, t.Band))
	}
	return rows
}

func staleReasonLine(row MemoryRow, textW int, c MemoryListLabels, t theme.Theme) string {
	if !row.Stale || row.Forgotten {
		return ""
	}
	arrow := t.Warn.Render("↳ ")
	switch strings.ToLower(strings.TrimSpace(row.StaleReason)) {
	case MemoryStaleNewerNote:
		if newer := oneLine(row.StaleNewer); newer != "" {
			label := c.StaleNewerLabel + " "
			if avail := textW - 2 - ansi.StringWidth(label); avail >= 6 {
				return arrow + t.Faint.Render(label) + t.Dim.Render(fitQuoted(newer, avail))
			}
		}
		return arrow + t.Dim.Render(fit(c.StaleNewerPlain, max(1, textW-2)))
	case MemoryStaleFileChanged:
		if file := oneLine(row.StaleFile); file != "" {
			label := c.StaleFileChanged + " "
			if avail := textW - 2 - ansi.StringWidth(label); avail >= 6 {
				return arrow + t.Faint.Render(label) + t.Dim.Render(suffix(file, avail))
			}
		}
		return arrow + t.Dim.Render(fit(c.StaleFileChangedPlain, max(1, textW-2)))
	case MemoryStaleFileGone:
		if file := oneLine(row.StaleFile); file != "" {
			label := c.StaleFileGone + " "
			if avail := textW - 2 - ansi.StringWidth(label); avail >= 6 {
				return arrow + t.Faint.Render(label) + t.Dim.Render(suffix(file, avail))
			}
		}
		return arrow + t.Dim.Render(fit(c.StaleFileGonePlain, max(1, textW-2)))
	default:
		return ""
	}
}

func (f Frame) renderMemoryActions(row MemoryRow, action int) string {
	c, t := f.Copy.MemoryList, f.Theme
	labels := []string{c.ActionChange, c.ActionForget}
	if row.Forgotten {
		labels = []string{c.ActionBringBack}
	} else if row.Stale {
		labels = append(labels, c.ActionKeep)
	}
	focused := max(1, min(action, len(labels))) - 1
	parts := make([]string, 0, len(labels))
	for i, label := range labels {
		if i == focused {
			parts = append(parts, t.Pill("▸ "+label, true))
		} else {
			parts = append(parts, t.Dim.Render(label))
		}
	}
	return strings.Join(parts, "   ")
}

func originGlyphStyle(origin string, t theme.Theme) (string, lipgloss.Style) {
	switch origin {
	case "said":
		return "•", t.Accent
	case "worked_out":
		return "◇", t.Info
	case "seen":
		return "◦", t.Tool
	default:
		return "·", t.Dim
	}
}

func paintRowSurface(barStyle, bg lipgloss.Style, content string, width int) string {
	surface, reset, _ := strings.Cut(bg.Render("x"), "x")
	if surface == "" {
		return barStyle.Render("▌ ") + content
	}
	pad := strings.Repeat(" ", max(0, width-ansi.StringWidth(content)))
	body := surface + strings.ReplaceAll(content+pad, reset, reset+surface) + reset
	return barStyle.Inherit(bg).Render("▌ ") + body
}

func hasSurface(s lipgloss.Style) bool {
	surface, _, _ := strings.Cut(s.Render("x"), "x")
	return surface != ""
}

func fitQuoted(q string, width int) string {
	if width <= 2 {
		return "“”"
	}
	return "“" + fit(q, width-2) + "”"
}

func formatMemoryDate(at, now time.Time, c MemoryListLabels) string {
	if at.IsZero() {
		return ""
	}
	if !now.IsZero() {
		at = at.In(now.Location())
		ny, nm, nd := now.Date()
		ay, am, ad := at.Date()
		if ny == ay && nm == am && nd == ad {
			return c.Today
		}
		yy, ym, yd := now.AddDate(0, 0, -1).Date()
		if yy == ay && ym == am && yd == ad {
			return c.Yesterday
		}
		if ny != ay {
			if c.Korean {
				return fmt.Sprintf("%d년 %d월 %d일", ay, int(am), ad)
			}
			return at.Format("Jan 2, 2006")
		}
	}
	if c.Korean {
		return fmt.Sprintf("%d월 %d일", int(at.Month()), at.Day())
	}
	return at.Format("Jan 2")
}
