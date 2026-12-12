package parts

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/x/ansi"
)

type MentionState struct {
	Query    string
	Items    []MentionItem
	Selected int
	Top      int
	Total    int
	Loading  bool
}

type MentionItem struct {
	Path       string
	Folder     bool
	Start, End int
}

const defaultMentionRows = 6

func MentionRows(f Frame, s MentionState, maxRows int) []string {
	c, t := f.Copy.Mention, f.Theme
	if f.Size == Tiny {
		return mentionRowsTiny(f, s)
	}
	w := min(f.Block, max(12, f.Width-2))

	if s.Loading {
		return []string{"  " + t.Tool.Render(RunningMark(f.Spin, t.Motion)) + " " + t.Dim.Render(fit(c.Loading, max(1, w-4)))}
	}
	if len(s.Items) == 0 {
		msg := c.EmptyQuery
		if q := oneLine(s.Query); q != "" {
			msg = fmt.Sprintf(c.EmptyMatch, fit(q, max(6, w-28)))
		}
		return []string{"  " + t.Faint.Render("· ") + t.Dim.Render(fit(msg, max(1, w-4)))}
	}

	limit := mentionLimit(maxRows)
	top, count := MentionVisible(f, s, limit)
	end := top + count
	selected := clampIndex(s.Selected, len(s.Items))
	total := max(s.Total, len(s.Items))

	q := oneLine(s.Query)
	head := "@"
	if q != "" {
		head += q
	}
	headText := t.Accent.Bold(true).Render(head) + t.Faint.Render(" · ") + t.Dim.Render(c.Title)
	if total > 0 {
		headText += t.Faint.Render(fmt.Sprintf(" (%d)", total))
	}
	rows := []string{"  " + ansi.Truncate(headText, w, "…")}

	if top > 0 {
		rows = append(rows, "    "+t.Faint.Render("↑ "+formatCount(c.MoreAbove, top)))
	}

	tagW := max(ansi.StringWidth(c.FolderMark), ansi.StringWidth(c.FileMark))
	for i := top; i < end; i++ {
		rows = append(rows, renderMentionItem(f, s.Items[i], i == selected, tagW, w))
	}
	if rest := total - end; rest > 0 {
		rows = append(rows, "    "+t.Faint.Render("· "+formatCount(c.MoreBelow, rest)))
	}
	return rows
}

func MentionVisible(f Frame, s MentionState, maxRows int) (top, count int) {
	n := len(s.Items)
	if n == 0 || s.Loading {
		return 0, 0
	}
	if f.Size == Tiny {
		return clampIndex(s.Selected, n), 1
	}
	limit := min(n, mentionLimit(maxRows))
	selected := clampIndex(s.Selected, n)
	top = clampIndex(s.Top, n)
	if top > n-limit {
		top = max(0, n-limit)
	}
	if selected < top {
		top = selected
	} else if selected >= top+limit {
		top = selected - limit + 1
	}
	return top, min(limit, n-top)
}

func MentionHint(f Frame, s MentionState) string {
	c, t := f.Copy.Mention, f.Theme
	esc := f.EscHint(c.CloseEsc)
	if f.Size == Tiny {
		if s.Loading || len(s.Items) == 0 {
			return t.Dim.Render(fit(esc, f.Width))
		}
		return t.Dim.Render(fit(c.TinyPickHint+" · "+esc, f.Width))
	}
	if s.Loading || len(s.Items) == 0 {
		return "  " + t.Dim.Render(fit(esc, max(1, f.Width-2)))
	}
	hints := []string{c.MoveHint, c.PickHint, esc}
	text := strings.Join(hints, " · ")
	for len(hints) > 1 && ansi.StringWidth(text)+2 > f.Width {
		hints = hints[1:]
		text = strings.Join(hints, " · ")
	}
	return "  " + t.Dim.Render(fit(text, max(1, f.Width-2)))
}

func CopiedAnswerLine(f Frame) string {
	return clipboardNoticeLine(f, "· ", f.Theme.OK, f.Copy.Clipboard.CopiedAnswer)
}

func CopiedRequestLine(f Frame) string {
	return clipboardNoticeLine(f, "· ", f.Theme.Info, f.Copy.Clipboard.CopiedRequest)
}

func CopyFailedLine(f Frame) string {
	return clipboardNoticeLine(f, "! ", f.Theme.Warn, f.Copy.Clipboard.CopyFailed)
}

func clipboardNoticeLine(f Frame, mark string, markStyle lipgloss.Style, text string) string {
	t := f.Theme
	if f.Size == Tiny {
		return markStyle.Render(mark) + t.Dim.Render(fit(text, max(1, f.Width-ansi.StringWidth(mark))))
	}
	w := min(f.Prose, f.Width)
	return "  " + markStyle.Render(mark) + t.Dim.Render(fit(text, max(1, w-4)))
}

func mentionLimit(maxRows int) int {
	if maxRows <= 0 {
		return defaultMentionRows
	}
	return maxRows
}

func mentionRowsTiny(f Frame, s MentionState) []string {
	c, t := f.Copy.Mention, f.Theme
	if s.Loading {
		return []string{t.Tool.Render(RunningMark(f.Spin, t.Motion)) + " " + t.Dim.Render(fit(c.TinyLoading, max(1, f.Width-2)))}
	}
	if len(s.Items) == 0 {
		return []string{t.Dim.Render(fit("· "+c.TinyEmpty, f.Width))}
	}
	item := s.Items[clampIndex(s.Selected, len(s.Items))]
	tag := c.FileMark
	tagStyle := t.Dim
	if item.Folder {
		tag = c.FolderMark
		tagStyle = t.Info
	}
	leadW := 2 + ansi.StringWidth(tag) + 1
	pathStr := renderMentionPath(item, max(6, f.Width-leadW), t.Ink, t)
	return []string{t.Accent.Bold(true).Render("▸ ") + tagStyle.Render(tag) + " " + pathStr}
}

func renderMentionItem(f Frame, item MentionItem, selected bool, tagW, width int) string {
	c, t := f.Copy.Mention, f.Theme
	tag := c.FileMark
	tagStyle := t.Faint
	if item.Folder {
		tag = c.FolderMark
		tagStyle = t.Info
	}
	padTag := strings.Repeat(" ", max(0, tagW-ansi.StringWidth(tag)))

	textStyle := t.Ink
	if selected {
		textStyle = t.Ink.Bold(true)
	}
	pathW := max(8, width-tagW-4)
	pathStr := renderMentionPath(item, pathW, textStyle, t)

	lead := "  "
	if selected {
		lead = t.Accent.Bold(true).Render("▸ ")
	}
	content := lead + tagStyle.Render(tag) + padTag + "  " + pathStr
	if !selected {
		return "  " + content
	}
	if !hasSurface(t.Sel) {
		return "  " + content
	}
	return "  " + padBarSurface(ansi.Truncate(content, width, "…"), t.Sel, width)
}

func renderMentionPath(item MentionItem, maxWidth int, textStyle lipgloss.Style, t theme.Theme) string {
	clean, s, e := sanitizeWithSpan(item.Path, item.Start, item.End)
	if item.Folder && clean != "" && !strings.HasSuffix(clean, "/") {
		clean += "/"
	}
	if clean == "" {
		return ""
	}
	colored := hasSurface(t.Hit)
	decW := 0
	if !colored && e > s {
		decW = 2
	}
	if ansi.StringWidth(clean)+decW <= maxWidth {
		return renderMatchedSnippet(clean, s, e, maxWidth, textStyle, t)
	}

	dir, base := splitMentionPath(clean)
	baseStart := len(dir)
	if dir == "" {
		return renderMatchedSnippet(clean, s, e, maxWidth, textStyle, t)
	}

	baseMatchW := 0
	if e > s && s >= baseStart {
		baseMatchW = decW
	}
	if ansi.StringWidth(base)+2+baseMatchW > maxWidth {
		return renderMatchedSnippet(clean, s, e, maxWidth, textStyle, t)
	}

	if e > s && s < baseStart {
		dirEnd := min(e, baseStart)
		dirBudget := maxWidth - ansi.StringWidth(base) - 2
		if dirBudget >= ansi.StringWidth(clean[s:dirEnd])+decW {
			dirPart := renderMatchedSnippet(dir, s, dirEnd, dirBudget, textStyle, t)
			basePart := textStyle.Render(base)
			if e > baseStart {
				basePart = renderMatchedSnippet(base, 0, e-baseStart, ansi.StringWidth(base)+decW, textStyle, t)
			}
			return dirPart + textStyle.Render("…/") + basePart
		}
		return renderMatchedSnippet(clean, s, e, maxWidth, textStyle, t)
	}

	basePart := textStyle.Render(base)
	if e > s && s >= baseStart {
		basePart = renderMatchedSnippet(base, s-baseStart, e-baseStart, ansi.StringWidth(base)+decW, textStyle, t)
	}
	prefixBudget := maxWidth - ansi.StringWidth(base) - baseMatchW - 2
	if prefixBudget <= 0 {
		return textStyle.Render("…/") + basePart
	}
	prefix := takeDirPrefix(dir, prefixBudget)
	if prefix == "" {
		return textStyle.Render("…/") + basePart
	}
	return textStyle.Render(prefix+"…/") + basePart
}

func splitMentionPath(p string) (dir, base string) {
	trimmed := strings.TrimSuffix(p, "/")
	slash := strings.LastIndexByte(trimmed, '/')
	if slash < 0 {
		return "", p
	}
	return p[:slash+1], p[slash+1:]
}

func takeDirPrefix(dir string, budget int) string {
	if idx := strings.IndexByte(dir, '/'); idx >= 0 {
		first := dir[:idx+1]
		if ansi.StringWidth(first) <= budget {
			best := first
			for pos := idx + 1; pos < len(dir); {
				next := strings.IndexByte(dir[pos:], '/')
				if next < 0 {
					break
				}
				cand := dir[:pos+next+1]
				if ansi.StringWidth(cand) > budget {
					break
				}
				best = cand
				pos += next + 1
			}
			return best
		}
	}
	return ansi.Truncate(dir, budget, "")
}
