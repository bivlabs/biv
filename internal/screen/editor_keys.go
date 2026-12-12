package screen

import (
	"cmp"
	"slices"
	"strings"

	"github.com/clipperhouse/displaywidth"
)

func (e *editor) lineKey(key string) bool {
	start, end := strings.LastIndexByte(e.text[:e.pos], '\n')+1, len(e.text)
	if d := strings.IndexByte(e.text[e.pos:], '\n'); d >= 0 {
		end = e.pos + d
	}
	switch key {
	case "home", "ctrl+a":
		e.pos = start
	case "end", "ctrl+e":
		e.pos = end
	case "ctrl+u":
		e.cut(start, e.pos)
	case "ctrl+k":
		e.cut(e.pos, end)
	default:
		return false
	}
	return true
}

func (e *editor) cut(a, b int) {
	a, b = min(a, b), max(a, b)
	e.text, e.pos = e.text[:a]+e.text[b:], a
	e.insert("")
}

type spot struct {
	at, row, col int
	alone        bool
}

func spots(text string, width int) []spot {
	var out []spot
	row, col, at := 0, 0, 0
	g := displaywidth.StringGraphemes(text)
	for g.Next() {
		raw, cells := g.Value(), g.Width()
		if raw == "\t" {
			cells = 4
		}
		if raw != "\n" && col+cells > width {
			row, col = row+1, 0
		}
		out = append(out, spot{at: at, row: row, col: col, alone: raw == "\n" && col == width})
		if raw == "\n" {
			row, col = row+1, 0
		} else {
			col += cells
		}
		at += len(raw)
	}
	if col == width {
		row, col = row+1, 0
	}
	return append(out, spot{at: at, row: row, col: col})
}

func (e *editor) move(key string, width int) bool {
	if key != "up" && key != "down" {
		return false
	}
	s := spots(e.text, max(4, width))
	i, _ := slices.BinarySearchFunc(s, e.pos, func(c spot, at int) int { return cmp.Compare(c.at, at) })
	here := s[i]
	row, col := here.row-1, here.col
	if key == "down" {
		row = here.row + 1
	}
	if here.alone {
		row, col = min(row+1, here.row+1), 0
	}
	if row < 0 || row > s[len(s)-1].row {
		return false
	}
	for _, c := range s {
		if c.row > row {
			break
		}
		if c.row == row && !c.alone && c.col <= col {
			e.pos = c.at
		}
	}
	return true
}
