package text

import (
	"strings"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/util"
)

func (r mdRender) text(n ast.Node, cls string, w, depth int) []Line {
	var iw inlineWriter
	r.inline(n, cls, depth, &iw)
	var out []Line
	for _, l := range iw.done() {
		for _, row := range wrapSegs(l, w) {
			out = append(out, Line{Segs: row})
		}
	}
	return out
}

type inlineWriter struct {
	lines [][]Seg
	cur   []Seg
}

func (iw *inlineWriter) add(t, c string) {
	iw.cur = addSeg(iw.cur, t, c)
}

func (iw *inlineWriter) newline() {
	iw.lines, iw.cur = append(iw.lines, iw.cur), nil
}

func (iw *inlineWriter) done() [][]Seg {
	if len(iw.cur) > 0 || len(iw.lines) == 0 {
		iw.newline()
	}
	return iw.lines
}

func (r mdRender) inline(parent ast.Node, base string, depth int, iw *inlineWriter) {
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		if depth >= mdMaxDepth {
			iw.add(r.plain(c), base)
			continue
		}
		switch c := c.(type) {
		case *ast.Text:
			iw.add(r.words(c.Segment.Value(r.src), c.IsRaw()), base)
			if c.SoftLineBreak() || c.HardLineBreak() {
				iw.newline()
			}
		case *ast.CodeSpan:
			code := strings.ReplaceAll(r.plain(c), "\n", " ")
			iw.add(code, strings.TrimSpace(base+" sea"))
		case *ast.Emphasis:
			cls := "i"
			if c.Level >= 2 {
				cls = "b"
			}
			r.inline(c, classes(cls, base), depth+1, iw)
		case *ast.Link:
			r.link(c, c.Destination, base, depth, iw)
		case *ast.Image:
			r.link(c, c.Destination, base, depth, iw)
		case *ast.AutoLink:
			iw.add(inert(string(c.Label(r.src))), classes("acc pre", base))
		case *ast.RawHTML:
			for i := 0; i < c.Segments.Len(); i++ {
				source := c.Segments.At(i)
				v := string(source.Value(r.src))
				iw.add(strings.TrimSuffix(v, "\n"), base)
				if strings.HasSuffix(v, "\n") {
					iw.newline()
				}
			}
		case *east.Strikethrough:
			r.inline(c, classes("s", base), depth+1, iw)
		case *east.TaskCheckBox:
		default:
			r.inline(c, base, depth+1, iw)
		}
	}
}

func (r mdRender) link(n ast.Node, dest []byte, base string, depth int, iw *inlineWriter) {
	r.inline(n, classes("acc pre", base), depth+1, iw)
	if d := r.words(dest, false); d != "" && d != r.plain(n) {
		iw.add(" ("+d+")", classes("dim", base))
	}
}

func (r mdRender) plain(n ast.Node) string {
	var b strings.Builder
	switch n := n.(type) {
	case *ast.Text:
		b.WriteString(r.words(n.Segment.Value(r.src), n.IsRaw()))
		if n.SoftLineBreak() {
			b.WriteByte(' ')
		}
		return b.String()
	case *ast.AutoLink:
		return inert(string(n.Label(r.src)))
	case *ast.RawHTML:
		for i := 0; i < n.Segments.Len(); i++ {
			source := n.Segments.At(i)
			b.WriteString(string(source.Value(r.src)))
		}
		return b.String()
	}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		b.WriteString(r.plain(c))
	}
	return b.String()
}

func (r mdRender) words(b []byte, raw bool) string {
	if !raw {
		b = util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(b)))
	}
	return inert(string(b))
}

func classes(cls, base string) string {
	return strings.TrimSpace(cls + " " + base)
}

func addSeg(out []Seg, t, c string) []Seg {
	if t == "" {
		return out
	}
	if n := len(out); n > 0 && out[n-1].Class == c {
		out[n-1].Text += t
		return out
	}
	return append(out, Seg{t, c})
}
