package parts

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/x/ansi"
)

type FindState struct {
	Query    string
	Caret    int
	Matches  []FindMatch
	Selected int
	Top      int
	Now      time.Time
}

type FindMatch struct {
	Who        string
	Text       string
	Start, End int
	At         time.Time
}

func FindFrame(f Frame, path string, redirected bool, s FindState, exitRow string) string {
	if f.Size == Tiny {
		return f.TinyNotice()
	}
	header := findHeader(f, path, redirected, s)
	queryBar, _ := findQueryBar(f, s)
	rule := findRule(f)
	topSection := append(header, queryBar, rule)
	bottom := findBottom(f, s, exitRow)
	room := max(1, f.Height-len(topSection)-len(bottom))

	var body []string
	switch {
	case strings.TrimSpace(s.Query) == "":
		body = findEmptyBody(f, room)
	case len(s.Matches) == 0:
		body = findNoMatchBody(f, s.Query, room)
	default:
		body = findMatchesBody(f, s, room)
	}
	return f.Join(topSection, body, nil, bottom, true)
}

func FindVisible(f Frame, s FindState, exitRow string) (top, count int) {
	if f.Size == Tiny || len(s.Matches) == 0 || strings.TrimSpace(s.Query) == "" {
		return 0, 0
	}
	header := findHeader(f, "", false, s)
	bottom := findBottom(f, s, exitRow)
	room := max(1, f.Height-len(header)-2-len(bottom))
	_, top, end := layoutFindWindow(f, s, room)
	return top, end - top
}

func FindQueryCursor(f Frame, s FindState) (x, y int) {
	if f.Size == Tiny {
		return 0, 0
	}
	_, x = findQueryBar(f, s)
	return x, 1
}

func FindFooter(f Frame, s FindState) string {
	f.Full = true
	c, t := f.Copy.Find, f.Theme
	status := f.bar(t.OK).Render("○ ") + f.bar(t.Dim).Render(c.Status)
	esc := f.EscHint(c.BackEsc)

	var hints []string
	if strings.TrimSpace(s.Query) != "" && len(s.Matches) > 0 {
		hints = []string{c.MoveHint, c.OpenHint, esc}
	} else {
		hints = []string{esc}
	}
	rightText := strings.Join(hints, " · ")
	for len(hints) > 1 && ansi.StringWidth(status)+ansi.StringWidth(rightText)+2 > f.Width {
		hints = hints[1:]
		rightText = strings.Join(hints, " · ")
	}
	right := f.bar(t.Dim).Render(rightText)
	availLeft := max(0, f.Width-ansi.StringWidth(right)-1)
	return f.split(ansi.Truncate(status, availLeft, "…"), right)
}

func findListWidth(f Frame) int {
	return max(20, min(f.Block, 96))
}

func findRule(f Frame) string {
	t := f.Theme
	style := t.Border
	if !hasSurface(t.Bar) && style.Render("─") == "─" {
		style = t.Faint
	}
	return style.Render(strings.Repeat("─", f.Width))
}

func findHeader(f Frame, path string, redirected bool, s FindState) []string {
	c, t := f.Copy.Find, f.Theme
	bar := f
	bar.Full = true
	left := t.Pill(brand, true) + bar.bar(t.Ink.Bold(true)).Render(" "+c.Title)

	var partsRight []string
	if folder := f.folder(path, redirected); folder != "" {
		partsRight = append(partsRight, folder)
	}
	if strings.TrimSpace(s.Query) != "" {
		if len(s.Matches) == 0 {
			partsRight = append(partsRight, c.NoMatchesShort)
		} else {
			sel := clampIndex(s.Selected, len(s.Matches)) + 1
			partsRight = append(partsRight, fmt.Sprintf(c.CountPosition, sel, len(s.Matches)))
		}
	}
	rightText := strings.Join(partsRight, " · ")
	avail := f.Width - ansi.StringWidth(left) - 2
	if rightText != "" && avail > 0 {
		if ansi.StringWidth(rightText) > avail && len(partsRight) > 1 {
			rightText = partsRight[len(partsRight)-1]
		}
		rightText = fit(rightText, avail)
	} else {
		rightText = ""
	}
	if rightText != "" {
		return []string{bar.split(left, bar.bar(t.Dim).Render(rightText))}
	}
	if hasSurface(t.Bar) {
		return []string{bar.split(left, "")}
	}
	return []string{left}
}

func findQueryBar(f Frame, s FindState) (row string, cursorX int) {
	c, t := f.Copy.Find, f.Theme
	prefix := "  " + t.Accent.Bold(true).Inherit(t.Band).Render("› ") + t.Dim.Inherit(t.Band).Render(c.QueryLabel+" ")
	prefixW := 4 + ansi.StringWidth(c.QueryLabel) + 1
	avail := max(4, f.Width-prefixW-2)

	q := cleanInlineText(s.Query)
	if q == "" {
		row = prefix + t.Faint.Inherit(t.Band).Render(fit(c.Placeholder, avail))
		return padBarSurface(row, t.Band, f.Width), min(f.Width-1, prefixW)
	}
	caret := clampUTF8Boundary(q, s.Caret)
	shown, caretOffset := windowQueryAroundCaret(q, caret, avail)
	row = prefix + t.Ink.Inherit(t.Band).Render(shown)
	return padBarSurface(row, t.Band, f.Width), min(f.Width-1, prefixW+caretOffset)
}

func padBarSurface(line string, surface lipgloss.Style, width int) string {
	if !hasSurface(surface) {
		return line
	}
	bg, reset, _ := strings.Cut(surface.Render("x"), "x")
	pad := strings.Repeat(" ", max(0, width-ansi.StringWidth(line)))
	return bg + strings.ReplaceAll(line+pad, reset, reset+bg) + reset
}

func findBottom(f Frame, s FindState, exitRow string) []string {
	bottom := []string{findRule(f)}
	if exitRow != "" {
		bottom = append(bottom, exitRow)
	}
	return append(bottom, FindFooter(f, s))
}

func findEmptyBody(f Frame, room int) []string {
	c, t := f.Copy.Find, f.Theme
	w := min(findListWidth(f), 68)
	var rows []string
	if room >= 4 {
		rows = append(rows, "")
	}
	for _, line := range strings.Split(ansi.Wrap(c.EmptyHint, w, ""), "\n") {
		rows = append(rows, "  "+t.Dim.Render(line))
	}
	return rows
}

func findNoMatchBody(f Frame, query string, room int) []string {
	c, t := f.Copy.Find, f.Theme
	w := min(findListWidth(f), 68)
	msg := fmt.Sprintf(c.NoMatches, fit(cleanInlineText(query), max(8, w-24)))
	var rows []string
	if room >= 4 {
		rows = append(rows, "")
	}
	for _, line := range strings.Split(ansi.Wrap(msg, w, ""), "\n") {
		rows = append(rows, "  "+t.Dim.Render(line))
	}
	return rows
}

func findMatchesBody(f Frame, s FindState, room int) []string {
	c, t := f.Copy.Find, f.Theme
	blocks, top, end := layoutFindWindow(f, s, room)
	var out []string
	if top > 0 {
		out = append(out, "  "+t.Faint.Render("↑ "+formatCount(c.MoreAbove, top)))
	}
	for i := top; i < end; i++ {
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, blocks[i]...)
	}
	if below := len(s.Matches) - end; below > 0 {
		if len(out) > 0 && len(out)+2 <= room {
			out = append(out, "")
		}
		out = append(out, "  "+t.Faint.Render("↓ "+formatCount(c.MoreBelow, below)))
	}
	if len(out) > room {
		out = out[:room]
	}
	return out
}

func layoutFindWindow(f Frame, s FindState, room int) (blocks map[int][]string, top, end int) {
	n := len(s.Matches)
	if n == 0 {
		return nil, 0, 0
	}
	selected := clampIndex(s.Selected, n)
	top = clampIndex(s.Top, n)

	blocks = make(map[int][]string, min(n, max(8, room)))
	rowAt := func(i int) []string {
		if b, ok := blocks[i]; ok {
			return b
		}
		b := renderFindMatch(f, s.Matches[i], i == selected, s.Now)
		blocks[i] = b
		return b
	}

	fitFrom := func(start int) int {
		used := 0
		if start > 0 {
			used += 2
		}
		i := start
		for i < n {
			need := len(rowAt(i))
			if i > start {
				need++
			}
			belowReserve := 0
			if i+1 < n {
				belowReserve = 2
			}
			if i > start && used+need+belowReserve > room {
				if i+1 < n && used+need+1 <= room {
					used += need
					i++
				}
				break
			}
			used += need
			i++
		}
		if i == start {
			i = start + 1
		}
		return i
	}

	if selected < top {
		top = selected
	}
	end = fitFrom(top)
	if selected >= end {
		lo := selected
		used := len(rowAt(selected))
		if selected+1 < n {
			used++
		}
		for lo > top {
			prev := len(rowAt(lo-1)) + 1
			above := 0
			if lo-1 > 0 {
				above = 2
			}
			if used+prev+above > room {
				break
			}
			used += prev
			lo--
		}
		top = lo
		end = fitFrom(top)
		for selected >= end && top < selected {
			top++
			end = fitFrom(top)
		}
	}
	return blocks, top, end
}

func renderFindMatch(f Frame, m FindMatch, selected bool, now time.Time) []string {
	c, t := f.Copy.Find, f.Theme
	listW := findListWidth(f)
	textW := max(12, listW-4)

	glyph, whoStyle := findWhoGlyphStyle(m.Who, t)
	textStyle := t.Ink
	if selected {
		textStyle = t.Ink.Bold(true)
	}
	snippet := renderMatchedSnippet(m.Text, m.Start, m.End, textW, textStyle, t)

	meta := whoStyle.Render(c.WhoLabel(m.Who))
	if when := formatRelativeTime(m.At, now, f.Copy.Time); when != "" {
		meta += t.Faint.Render(" · " + when)
	}
	meta = ansi.Truncate(meta, textW, "…")

	formatLine := func(lead, content string, bg lipgloss.Style) string {
		if !selected {
			return "  " + lead + content
		}
		inner := ansi.Truncate(lead+content, listW-2, "…")
		return "  " + paintRowSurface(whoStyle.Bold(true), bg, inner, listW-2)
	}

	line1Lead := "  " + whoStyle.Render(glyph) + " "
	line2Lead := "    "
	if selected {
		line1Lead = whoStyle.Render(glyph) + " "
		line2Lead = "  "
	}
	return []string{
		formatLine(line1Lead, snippet, t.Sel),
		formatLine(line2Lead, meta, t.Band),
	}
}

func findWhoGlyphStyle(who string, t theme.Theme) (string, lipgloss.Style) {
	switch who {
	case "you":
		return "›", t.Accent
	case "biv":
		return "•", t.Info
	case "step":
		return "◦", t.Tool
	default:
		return "·", t.Dim
	}
}
