package parts

import (
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestMarkTables(t *testing.T) {
	f := Frame{Theme: theme.Resolve(colorprofile.ASCII, true)}
	mark := f.mark()
	if len(mark) != 10 || len(markMask) != 10 {
		t.Fatal("wrong mark height")
	}
	emphasis := regexp.MustCompile(`\x1b\[[012]?m`)
	for i, row := range mark {
		glyphs := []rune(markGlyphs[i])
		mask := markMask[i]
		if len(glyphs) != 46 || len(mask) != 46 || ansi.StringWidth(row) != 46 || ansi.Strip(row) != markGlyphs[i] {
			t.Fatalf("row %d not aligned", i)
		}
		for j, g := range glyphs {
			switch mask[j] {
			case '.':
				if g != ' ' {
					t.Fatalf("unexpected glyph at %d,%d", i, j)
				}
			case 'S':
				if g != '░' {
					t.Fatalf("shadow mismatch at %d,%d", i, j)
				}
			case 'L', 'D':
				if !strings.ContainsRune("█▀▄", g) {
					t.Fatalf("solid mismatch at %d,%d", i, j)
				}
			default:
				t.Fatalf("unknown mask at %d,%d", i, j)
			}
		}
		if emphasis.ReplaceAllString(row, "") != markGlyphs[i] {
			t.Errorf("color appeared in row %d", i)
		}
	}
}

func TestMarkThreshold(t *testing.T) {
	for _, height := range []int{17, 18, 24} {
		f := Frame{Theme: theme.Resolve(colorprofile.ASCII, true), Copy: Words("ko"), Layout: Measure(60, height)}
		rows, marked := f.Empty("shop", true, nil, height-4, 0, time.Time{})
		plain := ansi.Strip(strings.Join(rows, "\n"))
		if marked != (height >= 18) || strings.Contains(plain, f.Copy.Safe) != marked || strings.ContainsRune(plain, '█') != marked {
			t.Errorf("height %d: header and mark ownership", height)
		}
	}
}
