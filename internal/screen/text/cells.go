package text

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/clipperhouse/displaywidth"
)

func inert(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02X`, s[i])
		case r == '\r' && strings.HasPrefix(s[i+1:], "\n"):
		case r == '\n':
			b.WriteByte('\n')
		case r == '\t':
			b.WriteString("    ")
		case r < 0x20:
			b.WriteByte('^')
			b.WriteByte(byte(r) + 0x40)
		case r == 0x7f:
			b.WriteString("^?")
		case r >= 0x80 && r <= 0x9f:
			fmt.Fprintf(&b, `\x%02X`, r)
		default:
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}

var cellWidths = func() displaywidth.Options {
	wide, _ := strconv.ParseBool(os.Getenv("RUNEWIDTH_EASTASIAN"))
	return displaywidth.Options{EastAsianWidth: wide}
}()

func width(s string) int { return cellWidths.String(s) }

func cut(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if width(s) <= n {
		return s
	}
	var out strings.Builder
	for _, r := range s {
		if width(out.String()+string(r)) > n-1 {
			break
		}
		out.WriteRune(r)
	}
	return out.String() + "…"
}

func wrap(text string, w int) []string {
	if w < 1 {
		w = 1
	}
	var lines []string
	for _, para := range strings.Split(text, "\n") {
		cur := ""
		for _, word := range strings.Split(para, " ") {
			for width(word) > w {
				if cur != "" {
					lines = append(lines, cur)
					cur = ""
				}
				head := fitPrefix(word, w)
				lines = append(lines, head)
				word = word[len(head):]
			}
			next := word
			if cur != "" {
				next = cur + " " + word
			}
			if cur != "" && width(next) > w {
				lines = append(lines, cur)
				cur = word
			} else {
				cur = next
			}
		}
		lines = append(lines, cur)
	}
	return lines
}

func fitPrefix(s string, w int) string {
	n := 0
	for i, r := range s {
		if n += width(string(r)); n > w {
			if i == 0 {
				_, size := utf8.DecodeRuneInString(s)
				return s[:size]
			}
			return s[:i]
		}
	}
	return s
}
