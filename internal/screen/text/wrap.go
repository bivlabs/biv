package text

import (
	"strings"
)

func mdLiteral(l string, w int) []Line {
	var out []Line
	for _, piece := range hardWrap([]Seg{segment(l, "")}, w, w) {
		out = append(out, Line{Segs: piece})
	}
	return out
}

func hardWrap(segs []Seg, first, rest int) [][]Seg {
	var out [][]Seg
	var cur []Seg
	used, limit := 0, max(1, first)
	for _, s := range segs {
		start := 0
		for i, r := range s.Text {
			rw := width(string(r))
			if used > 0 && used+rw > limit {
				if i > start {
					cur = append(cur, Seg{s.Text[start:i], s.Class})
				}
				out = append(out, cur)
				cur, used, limit, start = nil, 0, max(1, rest), i
			}
			used += rw
		}
		if start < len(s.Text) {
			cur = append(cur, Seg{s.Text[start:], s.Class})
		}
	}
	return append(out, cur)
}

func wrapSegs(segs []Seg, w int) [][]Seg {
	var b strings.Builder
	for _, s := range segs {
		b.WriteString(s.Text)
	}
	text := b.String()
	var out [][]Seg
	off := 0
	for _, row := range wrap(text, w) {
		for off < len(text) && text[off] == ' ' && !strings.HasPrefix(text[off:], row) {
			off++
		}
		out = append(out, sliceSegs(segs, off, off+len(row)))
		off += len(row)
	}
	return out
}

func sliceSegs(segs []Seg, a, b int) []Seg {
	var out []Seg
	off := 0
	for _, s := range segs {
		if lo, hi := max(a, off), min(b, off+len(s.Text)); lo < hi {
			out = append(out, Seg{s.Text[lo-off : hi-off], s.Class})
		}
		off += len(s.Text)
	}
	return out
}
