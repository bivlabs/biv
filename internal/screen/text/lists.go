package text

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
)

func (r mdRender) list(n *ast.List, w, depth int) []Line {
	var out []Line
	num := n.Start
	for item := n.FirstChild(); item != nil; item, num = item.NextSibling(), num+1 {
		if item.PreviousSibling() != nil && r.blankBefore(item) {
			out = append(out, Line{})
		}
		marker := []Seg{segment("• ", "dim")}
		if n.IsOrdered() {
			marker = []Seg{segment(r.itemNumber(item, num, n.Marker)+" ", "dim")}
		}
		if box, ok := taskBox(item); ok {
			if n.IsOrdered() {
				marker = append(marker, box)
			} else {
				marker = []Seg{box}
			}
		}
		mw := segsWidth(marker)
		rows := r.blocks(item, w-mw, depth+1)
		if len(rows) == 0 {
			rows = []Line{{}}
		}
		for k := range rows {
			lead := marker
			if k > 0 {
				lead = []Seg{segment(strings.Repeat(" ", mw), "")}
			}
			rows[k].Segs = append(append([]Seg{}, lead...), rows[k].Segs...)
		}
		out = append(out, rows...)
	}
	return out
}

func (r mdRender) itemNumber(item ast.Node, num int, delim byte) string {
	if c := item.FirstChild(); c != nil && c.Lines().Len() > 0 {
		start := c.Lines().At(0).Start
		lead := strings.TrimRight(string(r.src[bytes.LastIndexByte(r.src[:start], '\n')+1:start]), " ")
		mk := lead[strings.LastIndexAny(lead, " >")+1:]
		if n := len(mk) - 1; n > 0 && (mk[n] == '.' || mk[n] == ')') && strings.Trim(mk[:n], "0123456789") == "" {
			return mk
		}
	}
	return strconv.Itoa(num) + string(delim)
}

func taskBox(item ast.Node) (Seg, bool) {
	if c := item.FirstChild(); c != nil {
		if box, ok := c.FirstChild().(*east.TaskCheckBox); ok {
			if box.IsChecked {
				return segment("[x] ", "ok"), true
			}
			return segment("[ ] ", "dim"), true
		}
	}
	return Seg{}, false
}
