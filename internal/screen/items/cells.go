package items

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

func cells(s string) int { return ansi.StringWidth(s) }

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case unicode.IsControl(r):
			return ' '
		default:
			return r
		}
	}, ansi.Strip(s))
}

func label(s string, width int) string {
	if width < 1 {
		return ""
	}
	s = strings.Join(strings.Fields(clean(s)), " ")
	if cells(s) <= width {
		return s
	}
	head := ansi.Truncate(s, width-1, "")
	return head + strings.Repeat(" ", width-1-cells(head)) + "…"
}

func wrap(s string, width int) []string {
	if s == "" {
		return nil
	}
	return strings.Split(ansi.Wrap(clean(s), max(1, width), ""), "\n")
}
