package text

import (
	"bytes"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	gtext "github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var mdParser = goldmark.New(goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithInlineParsers(util.Prioritized(starEmphasis{}, 450)))).Parser()

const mdMaxDepth = 8

func Markdown(text string, w int) []Line {
	src := []byte(inert(text))
	r := mdRender{src: src}
	return r.blocks(mdParser.Parse(gtext.NewReader(src)), w, 0)
}

type mdRender struct{ src []byte }

func (r mdRender) blocks(parent ast.Node, w, depth int) []Line {
	if w < 8 || depth > mdMaxDepth {
		return r.literal(parent, w)
	}
	var out []Line
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		if _, def := c.(*ast.LinkReferenceDefinition); def {
			continue
		}
		if c.PreviousSibling() != nil && r.blankBefore(c) {
			out = append(out, Line{})
		}
		out = append(out, r.block(c, w, depth)...)
	}
	return out
}

func (r mdRender) block(n ast.Node, w, depth int) []Line {
	switch n := n.(type) {
	case *ast.Paragraph, *ast.TextBlock:
		return r.text(n, "", w, depth)
	case *ast.Heading:
		cls := "b"
		if n.Level <= 2 {
			cls = "acc b"
		}
		return r.text(n, cls, w, depth)
	case *ast.ThematicBreak:
		return []Line{{Segs: []Seg{segment(strings.Repeat("─", w), "faint")}}}
	case *ast.FencedCodeBlock:
		info := ""
		if n.Info != nil {
			info = string(n.Info.Segment.Value(r.src))
		}
		return Highlight(info, r.lines(n), r.fenceClosed(n), w)
	case *ast.CodeBlock:
		return Highlight("", r.lines(n), true, w)
	case *ast.Blockquote:
		rows := r.blocks(n, w-2, depth+1)
		for k := range rows {
			rows[k].Segs = append([]Seg{segment("┃ ", "faint")}, rows[k].Segs...)
		}
		return rows
	case *ast.List:
		return r.list(n, w, depth)
	case *east.Table:
		return r.table(n, w, depth)
	}
	return r.literal(n, w)
}

func (r mdRender) blankBefore(n ast.Node) bool {
	p := r.startOf(n)
	if p < 0 {
		return n.HasBlankPreviousLines()
	}
	ls := bytes.LastIndexByte(r.src[:p], '\n') + 1
	if ls == 0 {
		return false
	}
	prev := r.src[bytes.LastIndexByte(r.src[:ls-1], '\n')+1 : ls-1]
	return len(bytes.Trim(prev, " \t>")) == 0
}

func (r mdRender) startOf(n ast.Node) int {
	start := -1
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || c.Type() != ast.TypeBlock {
			return ast.WalkContinue, nil
		}
		if f, ok := c.(*ast.FencedCodeBlock); ok {
			switch {
			case f.Info != nil:
				start = f.Info.Segment.Start
			case f.Lines().Len() > 0:
				code := bytes.LastIndexByte(r.src[:f.Lines().At(0).Start], '\n')
				start = bytes.LastIndexByte(r.src[:max(0, code)], '\n') + 1
			}
			return ast.WalkStop, nil
		}
		if c.Lines().Len() > 0 {
			start = c.Lines().At(0).Start
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return start
}

func (r mdRender) lines(n ast.Node) []string {
	var out []string
	for i := 0; i < n.Lines().Len(); i++ {
		source := n.Lines().At(i)
		out = append(out, strings.TrimSuffix(string(source.Value(r.src)), "\n"))
	}
	return out
}

func (r mdRender) literal(n ast.Node, w int) []Line {
	var out []Line
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || c.Type() != ast.TypeBlock || c.Lines().Len() == 0 {
			return ast.WalkContinue, nil
		}
		for _, l := range r.lines(c) {
			out = append(out, mdLiteral(l, w)...)
		}
		if h, ok := c.(*ast.HTMLBlock); ok && h.HasClosure() {
			out = append(out, mdLiteral(strings.TrimSuffix(string(h.ClosureLine.Value(r.src)), "\n"), w)...)
		}
		return ast.WalkSkipChildren, nil
	})
	return out
}

func (r mdRender) fenceClosed(n *ast.FencedCodeBlock) bool {
	end := 0
	switch {
	case n.Lines().Len() > 0:
		end = n.Lines().At(n.Lines().Len() - 1).Stop
	case n.Info != nil:
		end = n.Info.Segment.Stop
	default:
		return true
	}
	rest := r.src[end:]
	if end == 0 || r.src[end-1] != '\n' {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			return false
		}
		rest = rest[i+1:]
	}
	if i := bytes.IndexByte(rest, '\n'); i >= 0 {
		rest = rest[:i]
	}
	rest = bytes.TrimLeft(rest, " >")
	return bytes.HasPrefix(rest, []byte("```")) || bytes.HasPrefix(rest, []byte("~~~"))
}
