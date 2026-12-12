package text

import "strings"

type Seg struct {
	Text, Class string
}

type Line struct {
	Segs     []Seg
	CopyText string
	OwnCopy  bool
	Continue bool
	SkipCopy bool
}

func segment(text, class string) Seg { return Seg{text, class} }

func segsWidth(segs []Seg) int {
	n := 0
	for _, s := range segs {
		n += width(s.Text)
	}
	return n
}

func (l Line) Plain() string {
	var b strings.Builder
	for _, s := range l.Segs {
		b.WriteString(s.Text)
	}
	return b.String()
}
