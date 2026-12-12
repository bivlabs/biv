package screen

import (
	"slices"
	"strings"
	"unicode"

	"github.com/clipperhouse/displaywidth"
)

type editor struct {
	text  string
	pos   int
	typed bool
}

func inputText(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func (e *editor) insert(s string) {
	e.insertFrom(s, false)
}

func (e *editor) insertFrom(s string, typed bool) {
	s = inputText(s)
	if s != "" {
		e.typed = typed && (e.text == "" || e.typed)
	}
	e.text = e.text[:e.pos] + s + e.text[e.pos:]
	e.pos += len(s)
	g := displaywidth.StringGraphemes(e.text)
	for end := 0; end < e.pos && g.Next(); {
		end += len(g.Value())
		if end >= e.pos {
			e.pos = end
			break
		}
	}
}

func (e *editor) edit(key string) bool {
	switch key {
	case "left", "right", "backspace", "delete", "ctrl+left", "alt+left", "alt+b", "ctrl+right", "alt+right", "alt+f", "ctrl+w", "alt+backspace":
		g := displaywidth.StringGraphemes(e.text)
		bounds := []int{0}
		for g.Next() {
			bounds = append(bounds, bounds[len(bounds)-1]+len(g.Value()))
		}
		i, _ := slices.BinarySearch(bounds, e.pos)
		space := func(j int) bool { return strings.TrimSpace(e.text[bounds[j]:bounds[j+1]]) == "" }
		start := e.pos
		switch key {
		case "left", "backspace":
			i = max(0, i-1)
		case "right", "delete":
			i = min(len(bounds)-1, i+1)
		case "ctrl+left", "alt+left", "alt+b", "ctrl+w", "alt+backspace":
			for i > 0 && space(i-1) {
				i--
			}
			for i > 0 && !space(i-1) {
				i--
			}
		default:
			for i+1 < len(bounds) && !space(i) {
				i++
			}
			for i+1 < len(bounds) && space(i) {
				i++
			}
		}
		e.pos = bounds[i]
		switch key {
		case "backspace", "delete", "ctrl+w", "alt+backspace":
			e.cut(start, e.pos)
		}
	default:
		return e.lineKey(key)
	}
	return true
}

func (e editor) layout(width int) ([]string, int, int) {
	width = max(4, width)
	var rows []string
	var line strings.Builder
	col, x, y, at := 0, 0, 0, 0
	flush := func() {
		rows = append(rows, line.String())
		line.Reset()
		col = 0
	}
	g := displaywidth.StringGraphemes(e.text)
	for g.Next() {
		raw := g.Value()
		s, cells := raw, g.Width()
		if raw == "\t" {
			s, cells = "    ", 4
		}
		if raw != "\n" && col+cells > width || raw == "\n" && at == e.pos && col == width {
			flush()
		}
		if at == e.pos {
			x, y = col, len(rows)
		}
		if raw == "\n" {
			flush()
		} else {
			line.WriteString(s)
			col += cells
		}
		at += len(raw)
	}
	if e.pos == at {
		if col == width {
			flush()
		}
		x, y = col, len(rows)
	}
	flush()
	top := max(0, y-4)
	return rows[top:min(len(rows), top+5)], min(x, width-1), y - top
}
