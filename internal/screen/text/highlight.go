package text

import (
	"go/scanner"
	"go/token"
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

type span struct {
	start, end int
	cls        string
}

const chromaLimit = 32 << 10

func fenceColour(lang string, size int, closed bool) (hl func(string) []span, note string) {
	name := strings.ToLower(lang)
	switch name {
	case "":
		return nil, ""
	case "go", "golang":
		return goSpans, ""
	case "json", "jsonl":
		return jsonSpans, ""
	}
	l := lexers.Get(name)
	switch {
	case l == nil || l.Config().Name == "plaintext":
		return nil, "not highlighted"
	case !closed:
		return nil, ""
	case size > chromaLimit:
		return nil, "too long to highlight"
	}
	return chromaSpans(l), ""
}

func chromaClass(t chroma.TokenType) string {
	switch {
	case t.InCategory(chroma.Comment):
		return "dim"
	case t == chroma.KeywordConstant || t.InSubCategory(chroma.LiteralNumber):
		return "sand"
	case t.InCategory(chroma.Keyword) || t == chroma.NameTag || t == chroma.GenericHeading || t == chroma.GenericSubheading:
		return "acc"
	case t.InSubCategory(chroma.LiteralString):
		return "sea"
	case t == chroma.GenericInserted:
		return "ok"
	case t == chroma.GenericDeleted:
		return "bad"
	}
	return ""
}

var chromaMemo struct {
	sync.Mutex
	spans map[string][]span
	size  int
	lexed int
}

var chromaMemoLimit = 4 << 20

func chromaSpans(l chroma.Lexer) func(string) []span {
	return func(src string) []span {
		key := l.Config().Name + "\x00" + src
		chromaMemo.Lock()
		sp, ok := chromaMemo.spans[key]
		chromaMemo.Unlock()
		if ok {
			return sp
		}
		sp = lexSpans(l, src)
		chromaMemo.Lock()
		if chromaMemo.spans == nil || chromaMemo.size+len(key) > chromaMemoLimit {
			chromaMemo.spans, chromaMemo.size = map[string][]span{}, 0
		}
		chromaMemo.spans[key] = sp
		chromaMemo.size += len(key)
		chromaMemo.lexed++
		chromaMemo.Unlock()
		return sp
	}
}

func lexSpans(l chroma.Lexer, src string) []span {
	it, err := l.Tokenise(&chroma.TokeniseOptions{State: "root"}, src)
	if err != nil {
		return nil
	}
	var out []span
	at := 0
	for t := it(); t != chroma.EOF; t = it() {
		if cls := chromaClass(t.Type); cls != "" {
			out = append(out, span{at, at + len(t.Value), cls})
		}
		at += len(t.Value)
	}
	return out
}

func goSpans(src string) []span {
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	var s scanner.Scanner
	s.Init(file, []byte(src), func(token.Position, string) {}, scanner.ScanComments)
	var out []span
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			return out
		}
		cls := ""
		switch {
		case tok == token.COMMENT:
			cls = "dim"
		case tok.IsKeyword():
			cls = "acc"
		case tok == token.STRING || tok == token.CHAR:
			cls = "sea"
		case tok == token.INT || tok == token.FLOAT || tok == token.IMAG:
			cls = "sand"
		case tok == token.IDENT && (lit == "true" || lit == "false" || lit == "nil" || lit == "iota"):
			cls = "sand"
		}
		if cls != "" {
			start := file.Offset(pos)
			out = append(out, span{start, start + len(lit), cls})
		}
	}
}

func jsonSpans(src string) []span {
	var out []span
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '"':
			j := i + 1
			for j < len(src) && src[j] != '"' && src[j] != '\n' {
				if src[j] == '\\' && j+1 < len(src) && src[j+1] != '\n' {
					j++
				}
				j++
			}
			if j < len(src) && src[j] == '"' {
				j++
			}
			k := j
			for k < len(src) && src[k] == ' ' {
				k++
			}
			cls := "sea"
			if k < len(src) && src[k] == ':' {
				cls = "acc"
			}
			out = append(out, span{i, j, cls})
			i = j
		case c == '-' || c >= '0' && c <= '9':
			j := i + 1
			for j < len(src) && strings.IndexByte("0123456789.eE+-", src[j]) >= 0 {
				j++
			}
			out = append(out, span{i, j, "sand"})
			i = j
		case c >= 'a' && c <= 'z':
			j := i
			for j < len(src) && src[j] >= 'a' && src[j] <= 'z' {
				j++
			}
			if word := src[i:j]; word == "true" || word == "false" || word == "null" {
				out = append(out, span{i, j, "sand"})
			}
			i = j
		default:
			i++
		}
	}
	return out
}

func codeSegs(body []string, hl func(string) []span) [][]Seg {
	out := make([][]Seg, len(body))
	if hl == nil {
		for i, l := range body {
			if l != "" {
				out[i] = []Seg{segment(l, "")}
			}
		}
		return out
	}
	src := strings.Join(body, "\n")
	cls := make([]string, len(src))
	for _, sp := range hl(src) {
		for k := max(0, sp.start); k < min(len(src), sp.end); k++ {
			cls[k] = sp.cls
		}
	}
	off := 0
	for i, l := range body {
		var segs []Seg
		for k := 0; k < len(l); {
			e := k + 1
			for e < len(l) && cls[off+e] == cls[off+k] {
				e++
			}
			segs = append(segs, Seg{l[k:e], cls[off+k]})
			k = e
		}
		out[i] = segs
		off += len(l) + 1
	}
	return out
}
