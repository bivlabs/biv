package parts

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

type Size uint8

const (
	Tiny Size = iota
	Compact
	Standard
	Wide
)

type Layout struct {
	Width, Height int
	Prose, Block  int
	Size          Size
}

func Measure(w, h int) Layout {
	l := Layout{Width: w, Height: h, Prose: max(0, w-2), Block: max(0, w-4)}
	switch {
	case w < 60 || h < 14:
		l.Size = Tiny
	case w < 80:
		l.Size = Compact
	case w < 120:
		l.Size = Standard
	default:
		l.Size = Wide
		l.Prose, l.Block = 88, min(112, w-4)
	}
	return l
}

func (l Layout) Join(header, conversation, card, bottom []string, full bool) string {
	room := max(0, l.Height-len(header)-len(card)-len(bottom))
	if len(conversation) > room {
		conversation = conversation[len(conversation)-room:]
	}
	rows := append([]string(nil), header...)
	rows = append(rows, conversation...)
	if full {
		rows = append(rows, make([]string, room-len(conversation))...)
	}
	rows = append(rows, card...)
	rows = append(rows, bottom...)
	return strings.Join(rows, "\n")
}

func oneLine(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, ansi.Strip(s)))
}

func fit(s string, w int) string {
	if ansi.StringWidth(s) <= w {
		return s
	}
	if w < 1 {
		return ""
	}
	prefix := ansi.Truncate(s, w-1, "")
	return prefix + strings.Repeat(" ", w-1-ansi.StringWidth(prefix)) + "…"
}

func suffix(s string, w int) string {
	if n := ansi.StringWidth(s); n > w {
		tail := ansi.TruncateLeft(s, n-w+1, "…")
		if ansi.StringWidth(tail) > w {
			tail = ansi.TruncateLeft(s, n-w+2, "…")
		}
		return tail
	}
	return s
}
