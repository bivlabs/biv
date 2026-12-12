package parts

import (
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

type GoBackState struct {
	Rows     []GoBackRow
	Selected int
	Top      int
	Now      time.Time
}

type GoBackRow struct {
	Text   string
	At     time.Time
	Retry  bool
	Images int
}

func (f Frame) GoBackCard(s GoBackState, height int) ([]string, int) {
	if f.Size == Tiny {
		return goBackTiny(f, s), 0
	}
	c, t := f.Copy.GoBack, f.Theme
	w := max(1, f.Block-4)

	count := goBackCountLabel(s.Rows, c)
	hint := goBackHint(f, s)
	filesLines := bulletLines("· ", t.Info.Inherit(t.Band), t.Dim.Inherit(t.Band), c.FilesStay, w)

	cardH := max(6, height)
	bodyRoom, useGap := goBackBodyRoom(cardH, len(filesLines))

	var body []string
	body = append(body, filesLines...)
	if useGap {
		body = append(body, "")
	}

	top := 0
	if len(s.Rows) == 0 {
		body = append(body, wrapStyled(c.Empty, w, t.Dim.Inherit(t.Band))...)
	} else {
		var rows []string
		rows, top = goBackBodyRows(f, s, bodyRoom, w)
		body = append(body, rows...)
	}

	card, _ := f.Card(c.Title, count, hint, body, 0, cardH, t.Accent)
	return card, top
}

func (f Frame) GoBackVisible(s GoBackState, height int) (top, count int) {
	if f.Size == Tiny || len(s.Rows) == 0 {
		return 0, 0
	}
	w := max(1, f.Block-4)
	filesLines := bulletLines("· ", f.Theme.Info, f.Theme.Dim, f.Copy.GoBack.FilesStay, w)
	bodyRoom, _ := goBackBodyRoom(max(6, height), len(filesLines))
	_, top, end := layoutGoBackWindow(f, s, bodyRoom, w)
	return top, end - top
}

func (f Frame) GoBackFooter(s GoBackState, now time.Time) string {
	c := f.Copy.GoBack
	esc := f.EscHint(c.CloseEsc)
	keys := esc
	if len(s.Rows) > 0 {
		action := c.EditAction
		if s.Rows[clampIndex(s.Selected, len(s.Rows))].Retry {
			action = c.SendAgainAction
		}
		keys = action + " · " + esc
	}
	return f.GateFooter("○ "+c.Status, keys, now)
}

func (f Frame) GoBackNotice(retry bool) []string {
	c, t := f.Copy.GoBack, f.Theme
	text := c.DoneEdit
	if retry {
		text = c.DoneRetry
	}
	w := min(f.Prose, f.Width)
	if w < 6 {
		return []string{t.Dim.Render(fit(text, max(1, f.Width)))}
	}
	inner := max(1, w-4)
	if ansi.StringWidth(text) <= inner {
		return []string{"  " + t.Info.Render("· ") + t.Dim.Render(text)}
	}
	var lines []string
	if head, tail, ok := strings.Cut(text, " · "); ok && ansi.StringWidth(head) <= inner {
		lines = append(lines, head)
		lines = append(lines, strings.Split(ansi.Wrap(tail, inner, ""), "\n")...)
	} else {
		lines = strings.Split(ansi.Wrap(text, inner, ""), "\n")
	}
	rows := make([]string, 0, len(lines))
	for i, line := range lines {
		if i == 0 {
			rows = append(rows, "  "+t.Info.Render("· ")+t.Dim.Render(line))
		} else {
			rows = append(rows, "    "+t.Dim.Render(line))
		}
	}
	return rows
}

func goBackBodyRoom(cardH, filesLines int) (room int, useGap bool) {
	cardRoom := max(2, cardH-4)
	useGap = cardRoom >= filesLines+5
	room = cardRoom - filesLines
	if useGap {
		room--
	}
	return max(2, room), useGap
}

func goBackHint(f Frame, s GoBackState) string {
	c, t := f.Copy.GoBack, f.Theme
	esc := f.EscHint(c.CloseEsc)
	if len(s.Rows) == 0 {
		return t.Dim.Inherit(t.Band).Render(esc)
	}
	action := c.EditAction
	if s.Rows[clampIndex(s.Selected, len(s.Rows))].Retry {
		action = c.SendAgainAction
	}
	moves := c.MoveHint + "  " + esc
	if len(s.Rows) == 1 {
		moves = esc
	}
	return t.Pill(action, true) + t.Dim.Inherit(t.Band).Render("  "+moves)
}

func goBackTiny(f Frame, s GoBackState) []string {
	c, t := f.Copy.GoBack, f.Theme
	esc := f.EscHint(c.CloseEsc)
	if len(s.Rows) == 0 {
		return []string{
			t.Accent.Bold(true).Render(fit(c.TinyTitle, f.Width)),
			t.Dim.Render(fit(c.Empty+" · "+esc, f.Width)),
		}
	}
	row := s.Rows[clampIndex(s.Selected, len(s.Rows))]
	head := c.TinyTitle + " · " + c.FilesStayShort
	action := c.TinyEditAction
	preview := goBackRowLabel(row, c)
	if row.Retry {
		action = c.SendAgainAction
		preview = "↻ " + preview
	}
	tail := " · " + action + " · " + esc
	avail := f.Width - 2 - ansi.StringWidth(tail)
	var line2 string
	if avail >= 8 {
		line2 = "▸ " + fit(preview, avail) + tail
	} else {
		line2 = fit(action+" · "+esc, f.Width)
	}
	return []string{
		t.Accent.Bold(true).Render(fit(head, f.Width)),
		t.Dim.Render(fit(line2, f.Width)),
	}
}

func goBackBodyRows(f Frame, s GoBackState, room, width int) ([]string, int) {
	c, t := f.Copy.GoBack, f.Theme
	blocks, top, end := layoutGoBackWindow(f, s, room, width)
	divider := t.Border.Inherit(t.Band).Render(strings.Repeat("─", width))
	if !hasSurface(t.Band) && t.Border.Render("─") == "─" {
		divider = t.Faint.Render(strings.Repeat("─", width))
	}
	showDivider := room >= 6

	var out []string
	if top > 0 {
		out = append(out, t.Faint.Inherit(t.Band).Render("  ↑ "+formatCount(c.MoreAbove, top)))
	}
	for i := top; i < end; i++ {
		out = append(out, blocks[i]...)
		if showDivider && i == 0 && s.Rows[0].Retry && i+1 < end {
			out = append(out, divider)
		}
	}
	if below := len(s.Rows) - end; below > 0 {
		out = append(out, t.Faint.Inherit(t.Band).Render("  ↓ "+formatCount(c.MoreBelow, below)))
	}
	if len(out) > room {
		out = out[:room]
	}
	return out, top
}

func layoutGoBackWindow(f Frame, s GoBackState, room, width int) (blocks map[int][]string, top, end int) {
	n := len(s.Rows)
	if n == 0 {
		return nil, 0, 0
	}
	selected := clampIndex(s.Selected, n)
	top = clampIndex(s.Top, n)
	showDivider := room >= 6

	blocks = make(map[int][]string, min(n, max(8, room)))
	rowAt := func(i int) []string {
		if b, ok := blocks[i]; ok {
			return b
		}
		b := renderGoBackRow(f, s.Rows[i], i == selected, s.Now, width)
		blocks[i] = b
		return b
	}
	dividerAfter := func(i, limit int) int {
		if showDivider && i == 0 && s.Rows[0].Retry && i+1 < limit {
			return 1
		}
		return 0
	}

	fitFrom := func(start int) int {
		used := 0
		if start > 0 {
			used++
		}
		i := start
		for i < n {
			need := len(rowAt(i))
			if i > start {
				need += dividerAfter(i-1, n)
			}
			belowReserve := 0
			if i+1 < n {
				belowReserve = 1
			}
			if i > start && used+need+belowReserve > room {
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
			prev := len(rowAt(lo-1)) + dividerAfter(lo-1, n)
			above := 0
			if lo-1 > 0 {
				above = 1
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

func renderGoBackRow(f Frame, row GoBackRow, selected bool, now time.Time, width int) []string {
	c, t := f.Copy.GoBack, f.Theme
	surface := t.Band
	if selected {
		surface = t.Sel
	}
	textW := max(8, width-4)
	pad := func(line string) string {
		if !hasSurface(surface) {
			return line
		}
		return line + surface.Render(strings.Repeat(" ", max(0, width-ansi.StringWidth(line))))
	}

	if row.Retry {
		lead := t.Accent.Inherit(surface).Render("  ↻ ")
		titleStyle := t.Ink.Inherit(surface)
		if selected {
			lead = t.Accent.Bold(true).Inherit(surface).Render("▸ ↻ ")
			titleStyle = t.Ink.Bold(true).Inherit(surface)
		}
		badge := " · " + c.RetryBadge
		titleText := fit(c.RetryTitle, max(1, textW-ansi.StringWidth(badge)))
		line1 := lead + titleStyle.Render(titleText) + t.Dim.Inherit(surface).Render(badge)
		rows := []string{pad(line1)}

		preview := oneLine(row.Text)
		if preview != "" || row.Images > 0 {
			var sub string
			picSuffix := ""
			if row.Images > 0 {
				picText := formatCount(c.PicturesCount, row.Images)
				if preview != "" {
					picSuffix = " · " + picText
				} else {
					picSuffix = picText
				}
			}
			if preview != "" {
				qW := max(6, textW-ansi.StringWidth(picSuffix))
				sub = t.Dim.Inherit(surface).Render(fitQuoted(preview, qW))
				if picSuffix != "" {
					sub += t.Faint.Inherit(surface).Render(" · ") + t.Info.Inherit(surface).Render(formatCount(c.PicturesCount, row.Images))
				}
			} else {
				sub = t.Info.Inherit(surface).Render(picSuffix)
			}
			rows = append(rows, pad(surface.Render("    ")+sub))
		}
		return rows
	}

	lead := t.Faint.Inherit(surface).Render("  ○ ")
	textStyle := t.Ink.Inherit(surface)
	if selected {
		lead = t.Accent.Bold(true).Inherit(surface).Render("▸ ● ")
		textStyle = t.Ink.Bold(true).Inherit(surface)
	}
	label := goBackRowLabel(row, c)
	var textLines []string
	if selected {
		textLines = strings.Split(ansi.Wrap(label, textW, ""), "\n")
		if len(textLines) > 2 {
			textLines = textLines[:2]
			textLines[1] = fit(textLines[1], textW)
		}
	} else {
		textLines = []string{fit(label, textW)}
	}

	rows := make([]string, 0, len(textLines)+1)
	for i, line := range textLines {
		prefix := surface.Render("    ")
		if i == 0 {
			prefix = lead
		}
		rows = append(rows, pad(prefix+textStyle.Render(line)))
	}

	var metaParts []string
	if when := formatRelativeTime(row.At, now, f.Copy.Time); when != "" {
		metaParts = append(metaParts, t.Faint.Inherit(surface).Render(when))
	}
	if row.Images > 0 {
		metaParts = append(metaParts, t.Info.Inherit(surface).Render(formatCount(c.PicturesTextOnly, row.Images)))
	}
	if len(metaParts) > 0 {
		meta := strings.Join(metaParts, t.Faint.Inherit(surface).Render(" · "))
		rows = append(rows, pad(surface.Render("    ")+ansi.Truncate(meta, textW, "…")))
	}
	return rows
}

func goBackCountLabel(rows []GoBackRow, c GoBackLabels) string {
	if len(rows) == 0 {
		return ""
	}
	n := 0
	for _, r := range rows {
		if !r.Retry {
			n++
		}
	}
	if n == 0 {
		n = len(rows)
	}
	return formatCount(c.Count, n)
}

func goBackRowLabel(row GoBackRow, c GoBackLabels) string {
	if text := oneLine(row.Text); text != "" {
		return text
	}
	if row.Images > 0 {
		return c.PicturesOnlyRequest
	}
	return c.EmptyRequest
}
