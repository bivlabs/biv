package text

import (
	"unicode"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	gtext "github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

type starEmphasis struct{}

func (starEmphasis) Trigger() []byte { return []byte{'*'} }

func (s starEmphasis) Parse(_ ast.Node, block gtext.Reader, pc parser.Context) ast.Node {
	before := block.PrecendingCharacter()
	line, segment := block.PeekLine()
	n := 0
	for n < len(line) && line[n] == '*' {
		n++
	}
	after := ' '
	if n < len(line) {
		after = util.ToRune(line, n)
	}
	beforeSpace, afterSpace := util.IsSpaceRune(before), util.IsSpaceRune(after)
	beforePunct, afterPunct := util.IsPunctRune(before), util.IsPunctRune(after)
	opens := !afterSpace && (!afterPunct || beforeSpace || beforePunct || unspaced(before))
	closes := !beforeSpace && (!beforePunct || afterSpace || afterPunct || unspaced(after))
	d := parser.NewDelimiter(opens, closes, n, '*', s)
	d.Segment = segment.WithStop(segment.Start + n)
	block.Advance(n)
	pc.PushDelimiter(d)
	return d
}

func (starEmphasis) IsDelimiter(b byte) bool { return b == '*' }

func (starEmphasis) CanOpenCloser(opener, closer *parser.Delimiter) bool {
	return opener.Char == closer.Char
}

func (starEmphasis) OnMatch(consumes int) ast.Node { return ast.NewEmphasis(consumes) }

func unspaced(r rune) bool {
	return unicode.In(r, unicode.Hangul, unicode.Han, unicode.Hiragana, unicode.Katakana)
}
