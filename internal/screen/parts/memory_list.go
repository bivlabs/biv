package parts

import (
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

type MemoryListState struct {
	Rows     []MemoryRow
	Selected int
	Action   int
	Top      int
	Loading  bool
	Notice   string
	Now      time.Time
}

const (
	MemoryStaleNewerNote   = "newer_note"
	MemoryStaleFileChanged = "file_changed"
	MemoryStaleFileGone    = "file_gone"
)

type MemoryRow struct {
	Text        string
	Origin      string
	Scope       string
	Since       time.Time
	Evidence    []string
	Always      bool
	Stale       bool
	StaleReason string
	StaleNewer  string
	StaleFile   string
	Forgotten   bool
}

func MemoryRowActionCount(row MemoryRow) int {
	if row.Forgotten {
		return 1
	}
	if row.Stale {
		return 3
	}
	return 2
}

func (f Frame) MemoryListFrame(path string, redirected bool, s MemoryListState, exitRow string) string {
	if f.Size == Tiny {
		return f.TinyNotice()
	}
	header := f.memoryListHeader(path, redirected, s)
	bottom := f.memoryListBottom(s, exitRow)
	room := max(1, f.Height-len(header)-len(bottom))

	var body []string
	switch {
	case s.Loading && len(s.Rows) == 0:
		body = f.memoryListLoading(room)
	case len(s.Rows) == 0:
		body = f.memoryListEmpty(room)
	default:
		body = f.memoryListBody(s, room)
	}
	return f.Join(header, body, nil, bottom, true)
}

func (f Frame) MemoryListVisible(s MemoryListState, exitRow string) (top, count int) {
	if f.Size == Tiny || len(s.Rows) == 0 {
		return 0, 0
	}
	header := f.memoryListHeader("", false, s)
	bottom := f.memoryListBottom(s, exitRow)
	room := max(1, f.Height-len(header)-len(bottom))
	_, top, end := f.layoutMemoryWindow(s, room)
	return top, end - top
}

func (f Frame) MemoryListFooter(s MemoryListState) string {
	f.Full = true
	c, t := f.Copy.MemoryList, f.Theme
	status := f.bar(t.OK).Render("○ ") + f.bar(t.Dim).Render(c.StatusList)
	if s.Loading {
		status = f.bar(t.Tool).Render(RunningMark(f.Spin, t.Motion)+" ") + f.bar(t.Dim).Render(c.StatusLoading)
	}

	var hints []string
	esc := f.EscHint(c.CloseEsc)
	switch {
	case s.Loading || len(s.Rows) == 0:
		hints = []string{esc}
	case s.Action > 0 && s.Selected >= 0 && s.Selected < len(s.Rows):
		esc = f.EscHint(c.BackEsc)
		if MemoryRowActionCount(s.Rows[s.Selected]) > 1 {
			hints = []string{c.SwitchActionHint, c.RunActionHint, esc}
		} else {
			hints = []string{c.RunActionHint, esc}
		}
	default:
		hints = []string{c.MoveHint, c.ActionsHint, esc}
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

func (f Frame) memoryListWidth() int {
	return max(20, min(f.Block, 96))
}

func (f Frame) memoryListHeader(path string, redirected bool, s MemoryListState) []string {
	c, t := f.Copy.MemoryList, f.Theme
	bar := f
	bar.Full = true

	left := t.Pill(brand, true) + bar.bar(t.Ink.Bold(true)).Render(" "+c.Title)

	var partsRight []string
	if folder := f.folder(path, redirected); folder != "" {
		partsRight = append(partsRight, folder)
	}
	if s.Loading {
		partsRight = append(partsRight, c.LoadingShort)
	} else if len(s.Rows) > 0 {
		active, forgotten := 0, 0
		for _, r := range s.Rows {
			if r.Forgotten {
				forgotten++
			} else {
				active++
			}
		}
		if active > 0 {
			partsRight = append(partsRight, formatCount(c.Count, active))
		}
		if forgotten > 0 {
			partsRight = append(partsRight, formatCount(c.ForgottenCount, forgotten))
		}
	}
	rightText := strings.Join(partsRight, " · ")
	avail := f.Width - ansi.StringWidth(left) - 2
	if rightText != "" && avail > 0 {
		if ansi.StringWidth(rightText) > avail && len(partsRight) > 1 {
			rightText = strings.Join(partsRight[1:], " · ")
		}
		rightText = fit(rightText, avail)
	} else {
		rightText = ""
	}

	var top string
	if rightText != "" {
		top = bar.split(left, bar.bar(t.Dim).Render(rightText))
	} else if hasSurface(t.Bar) {
		top = bar.split(left, "")
	} else {
		top = left
	}
	return []string{top, ""}
}

func (f Frame) memoryListBottom(s MemoryListState, exitRow string) []string {
	t := f.Theme
	ruleStyle := t.Border
	if !hasSurface(t.Bar) && ruleStyle.Render("─") == "─" {
		ruleStyle = t.Faint
	}
	bottom := []string{ruleStyle.Render(strings.Repeat("─", f.Width))}
	if notice := oneLine(s.Notice); notice != "" {
		w := max(1, f.Width-4)
		var lines []string
		if ansi.StringWidth(notice) <= w {
			lines = []string{notice}
		} else if head, tail, ok := strings.Cut(notice, " · "); ok && ansi.StringWidth(head) <= w && ansi.StringWidth(tail) <= w {
			lines = []string{head, tail}
		} else {
			lines = strings.Split(ansi.Wrap(notice, w, ""), "\n")
			if len(lines) > 2 {
				lines = lines[:2]
				lines[1] = fit(lines[1], w)
			}
		}
		for i, line := range lines {
			if i == 0 {
				bottom = append(bottom, "  "+t.Info.Render("· ")+t.Ink.Render(line))
			} else {
				bottom = append(bottom, "    "+t.Ink.Render(line))
			}
		}
	}
	if exitRow != "" {
		bottom = append(bottom, exitRow)
	}
	bottom = append(bottom, f.MemoryListFooter(s))
	return bottom
}

func (f Frame) memoryListLoading(room int) []string {
	c, t := f.Copy.MemoryList, f.Theme
	line := "  " + t.Tool.Render(RunningMark(f.Spin, t.Motion)) + " " + t.Dim.Render(fit(c.Loading, max(1, f.Width-6)))
	if room >= 4 {
		return []string{"", line}
	}
	return []string{line}
}

func (f Frame) memoryListEmpty(room int) []string {
	c, t := f.Copy.MemoryList, f.Theme
	w := min(f.memoryListWidth(), 68)
	var rows []string
	if room >= 6 {
		rows = append(rows, "")
	}
	rows = append(rows, "  "+t.Ink.Bold(true).Render(fit(c.EmptyTitle, w)))
	rows = append(rows, "")
	for _, line := range strings.Split(ansi.Wrap(c.EmptyBody, w, ""), "\n") {
		rows = append(rows, "  "+t.Dim.Render(line))
	}
	return rows
}

func (f Frame) memoryListBody(s MemoryListState, room int) []string {
	c, t := f.Copy.MemoryList, f.Theme
	rendered, top, end := f.layoutMemoryWindow(s, room)
	var out []string
	if top > 0 {
		out = append(out, "  "+t.Faint.Render("↑ "+formatCount(c.MoreAbove, top)))
	}
	for i := top; i < end; i++ {
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, rendered[i]...)
	}
	if below := len(s.Rows) - end; below > 0 {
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

func (f Frame) layoutMemoryWindow(s MemoryListState, room int) (blocks map[int][]string, top, end int) {
	n := len(s.Rows)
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
		b := f.renderMemoryRow(s.Rows[i], i == selected, s.Action, s.Now)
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

func clampIndex(i, n int) int {
	if n <= 0 || i < 0 {
		return 0
	}
	if i >= n {
		return n - 1
	}
	return i
}
