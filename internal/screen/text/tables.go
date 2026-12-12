package text

import (
	"bytes"
	"strings"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
)

func (r mdRender) table(n *east.Table, w, depth int) []Line {
	cols := len(n.Alignments)
	var rows [][][]Seg
	for row := n.FirstChild(); row != nil; row = row.NextSibling() {
		base := ""
		if _, head := row.(*east.TableHeader); head {
			base = "b"
		}
		cells := make([][]Seg, cols)
		j := 0
		for cell := row.FirstChild(); cell != nil && j < cols; cell, j = cell.NextSibling(), j+1 {
			var iw inlineWriter
			r.inline(cell, base, depth+1, &iw)
			for _, l := range iw.done() {
				cells[j] = append(cells[j], l...)
			}
		}
		rows = append(rows, cells)
	}
	widths := make([]int, cols)
	for _, row := range rows {
		for j, c := range row {
			widths[j] = max(widths[j], segsWidth(c))
		}
	}
	total := 2 * (cols - 1)
	for _, cw := range widths {
		total += cw
	}
	src := r.tableLines(n)
	if len(src) == 0 || r.dropsCells(src, cols) {
		var out []Line
		for _, l := range src {
			out = append(out, mdLiteral(l, w)...)
		}
		return out
	}
	if total > w {
		budget := w - 2*(cols-1)
		if budget/cols < 32 {
			var out []Line
			for i, row := range rows {
				if i == 0 && len(rows) > 1 {
					continue
				}
				if i > 1 {
					out = append(out, Line{})
				}
				for j, cell := range row {
					var segs []Seg
					if i > 0 && segsWidth(rows[0][j]) > 0 {
						segs = append(segs, rows[0][j]...)
						segs = append(segs, segment(": ", "dim"))
					}
					segs = append(segs, cell...)
					for _, wrapped := range wrapSegs(segs, w) {
						out = append(out, Line{Segs: wrapped})
					}
				}
			}
			return out
		}
		fitted := make([]bool, cols)
		remaining := cols
		for remaining > 0 {
			share := budget / remaining
			settled := false
			for j, cw := range widths {
				if !fitted[j] && cw <= share {
					fitted[j] = true
					budget -= cw
					remaining--
					settled = true
				}
			}
			if settled {
				continue
			}
			for j := range widths {
				if !fitted[j] {
					widths[j] = budget / remaining
					budget -= widths[j]
					remaining--
					fitted[j] = true
				}
			}
		}
	}
	align := make([]byte, cols)
	for j, a := range n.Alignments {
		switch a {
		case east.AlignRight:
			align[j] = 'r'
		case east.AlignCenter:
			align[j] = 'c'
		}
	}
	var out []Line
	for i, row := range rows {
		cells := make([][][]Seg, cols)
		height := 1
		for j := range cols {
			cells[j] = wrapSegs(row[j], max(1, widths[j]))
			height = max(height, len(cells[j]))
		}
		for k := range height {
			var segs []Seg
			for j := range cols {
				if j > 0 {
					segs = append(segs, segment("  ", ""))
				}
				var cell []Seg
				if k < len(cells[j]) {
					cell = cells[j][k]
				}
				segs = append(segs, alignCell(cell, widths[j], align[j])...)
			}
			out = append(out, Line{Segs: segs})
		}
		if i == 0 {
			var rule []Seg
			for j := range cols {
				if j > 0 {
					rule = append(rule, segment("  ", ""))
				}
				rule = append(rule, segment(strings.Repeat("─", widths[j]), "faint"))
			}
			out = append(out, Line{Segs: rule})
		}
	}
	return out
}

func (r mdRender) tableLines(n *east.Table) []string {
	lo, hi := -1, -1
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering && c.Type() == ast.TypeBlock {
			for i := 0; i < c.Lines().Len(); i++ {
				s := c.Lines().At(i)
				if lo < 0 || s.Start < lo {
					lo = s.Start
				}
				hi = max(hi, s.Stop)
			}
		}
		return ast.WalkContinue, nil
	})
	if lo < 0 {
		return nil
	}
	lo = bytes.LastIndexByte(r.src[:lo], '\n') + 1
	if i := bytes.IndexByte(r.src[hi:], '\n'); i >= 0 {
		hi += i
	} else {
		hi = len(r.src)
	}
	return strings.Split(string(r.src[lo:hi]), "\n")
}

func (r mdRender) dropsCells(src []string, cols int) bool {
	for _, l := range src {
		if cells, ok := tableCells(l); ok && len(cells) > cols {
			return true
		}
	}
	return false
}

func tableCells(l string) ([]string, bool) {
	s := strings.TrimSpace(l)
	if !strings.Contains(s, "|") {
		return nil, false
	}
	s = strings.TrimPrefix(s, "|")
	if strings.HasSuffix(s, "|") && !strings.HasSuffix(s, `\|`) {
		s = s[:len(s)-1]
	}
	var cells []string
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && i+1 < len(s) && s[i+1] == '|':
			b.WriteByte('|')
			i++
		case s[i] == '|':
			cells = append(cells, strings.TrimSpace(b.String()))
			b.Reset()
		default:
			b.WriteByte(s[i])
		}
	}
	return append(cells, strings.TrimSpace(b.String())), true
}

func alignCell(segs []Seg, w int, align byte) []Seg {
	gap := w - segsWidth(segs)
	left := 0
	switch align {
	case 'r':
		left = gap
	case 'c':
		left = gap / 2
	}
	var out []Seg
	if left > 0 {
		out = append(out, segment(strings.Repeat(" ", left), ""))
	}
	out = append(out, segs...)
	if gap-left > 0 {
		out = append(out, segment(strings.Repeat(" ", gap-left), ""))
	}
	return out
}
