package parts

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestTrialGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	kinds := []struct {
		prefix string
		rows   func(Frame, string) []string
	}{
		{"trial-line", trialLineRows},
		{"trial-pick", trialPickRows},
	}

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, kind := range kinds {
			for _, lang := range []string{"ko", "en"} {
				for _, width := range []int{64, 80} {
					name := fmt.Sprintf("%s-%s-%dx24", kind.prefix, lang, width)
					t.Run(name, func(t *testing.T) {
						rows := kind.rows(trialFrame(lang, width, 24), lang)
						for i, row := range rows {
							plain := ansi.Strip(row)
							if n := ansi.StringWidth(plain); n > width {
								t.Errorf("row %d exceeds %d cells (%d): %q", i+1, width, n, plain)
							}
							if strings.HasSuffix(plain, " ") {
								t.Errorf("row %d has trailing space: %q", i+1, plain)
							}
							rows[i] = plain
						}
						checkPartsGolden(t, name, strings.Join(rows, "\n"))
					})
				}
			}
		}
	})

	t.Run("styled", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		for _, kind := range kinds {
			for _, mode := range []string{"dark", "light"} {
				for _, lang := range []string{"ko", "en"} {
					name := fmt.Sprintf("%s-styled-%s-%s-80x24", kind.prefix, mode, lang)
					t.Run(name, func(t *testing.T) {
						t.Setenv("BIV_THEME", mode)
						f := Frame{Layout: Measure(80, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.TrueColor, mode == "dark")}
						rows := kind.rows(f, lang)
						out := strings.Join(rows, "\n")
						if !strings.Contains(out, "\x1b[38;2;") {
							t.Fatal("styled trial rows missing color sequences")
						}
						for i, row := range rows {
							if n := ansi.StringWidth(row); n > 80 {
								t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, ansi.Strip(row))
							}
						}
						checkPartsGolden(t, name, out)
					})
				}
			}
		}
	})
}
