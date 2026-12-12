package parts

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func briefCheckTrialRow(lang string) BriefRow {
	if lang == "ko" {
		return BriefRow{Label: "고르시기 전에", Value: "방법마다 빠른 시안을 만들어요"}
	}
	return BriefRow{Label: "Before picking", Value: "I'll make a quick trial of each way"}
}

func sampleMaxWaysWithTrialBriefRows(lang string) (maxWayFixture, []BriefRow) {
	fx := sampleMaxWaysBriefRows(lang)
	rows := append(append([]BriefRow(nil), fx.rows...), briefCheckTrialRow(lang))
	return fx, rows
}

func TestBriefCheckNineRowsWithTrials(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			fx, rows := sampleMaxWaysWithTrialBriefRows(lang)
			trialRow := rows[len(rows)-1]
			recHead := string([]rune(fx.recApproach)[:6])
			alt1Head := string([]rune(fx.alt1App)[:6])
			alt2Head := string([]rune(fx.alt2App)[:6])
			recWhyHead := string([]rune(fx.recWhy)[:6])

			for _, width := range []int{64, 80} {
				f := Frame{Layout: Measure(width, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				bodyW := f.Block - 4
				rendered := BriefCheckRows(f, rows, bodyW)
				if len(rendered) != 10 {
					t.Errorf("%dx24 9-row trials card returned %d lines, want 10:\n%s",
						width, len(rendered), ansi.Strip(strings.Join(rendered, "\n")))
				}
				card, top := renderBriefCheckCard(f, lang, rows, 17)
				plainCard := ansi.Strip(card)
				if top != 0 {
					t.Errorf("%dx24 9-row trials card scrolled top=%d, want 0:\n%s", width, top, plainCard)
				}
				for _, r := range rows {
					if !strings.Contains(plainCard, r.Label) {
						t.Errorf("%dx24 9-row trials card missing label %q:\n%s", width, r.Label, plainCard)
					}
				}
				if !strings.Contains(plainCard, trialRow.Value) {
					t.Errorf("%dx24 9-row trials card truncated trial row %q:\n%s", width, trialRow.Value, plainCard)
				}
				for _, want := range []string{recHead, alt1Head, "· " + alt2Head} {
					if !strings.Contains(plainCard, want) {
						t.Errorf("%dx24 9-row trials card missing way prefix %q:\n%s", width, want, plainCard)
					}
				}
				for i, line := range rendered {
					plain := ansi.Strip(line)
					if n := ansi.StringWidth(plain); n > bodyW {
						t.Errorf("%dx24 row %d exceeds %d cells (%d): %q", width, i+1, bodyW, n, plain)
					}
					if strings.HasSuffix(plain, " ") {
						t.Errorf("%dx24 row %d has trailing space: %q", width, i+1, plain)
					}
				}
			}

			fTall := Frame{Layout: Measure(80, 26), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
			tallCard, tallTop := renderBriefCheckCard(fTall, lang, rows, 19)
			plainTall := ansi.Strip(tallCard)
			if tallTop != 0 {
				t.Errorf("80x26 9-row trials card scrolled top=%d, want 0", tallTop)
			}
			for _, want := range []string{"· " + recWhyHead, "· " + alt2Head} {
				if !strings.Contains(plainTall, want) {
					t.Errorf("80x26 9-row trials card missing %q:\n%s", want, plainTall)
				}
			}
		})
	}
}

func TestBriefCheckTrialsGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			_, rows := sampleMaxWaysWithTrialBriefRows(lang)
			for _, width := range []int{64, 80} {
				name := fmt.Sprintf("brief-check-trials-%s-%dx24", lang, width)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(width, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					card, top := renderBriefCheckCard(f, lang, rows, 17)
					if top != 0 {
						t.Fatalf("%s scrolled top=%d, want 0:\n%s", name, top, ansi.Strip(card))
					}
					out := ansi.Strip(card)
					for i, row := range strings.Split(out, "\n") {
						if n := ansi.StringWidth(row); n > width {
							t.Errorf("row %d exceeds %d cells (%d): %q", i+1, width, n, row)
						}
						if strings.HasSuffix(row, " ") {
							t.Errorf("row %d has trailing space: %q", i+1, row)
						}
					}
					checkPartsGolden(t, name, out)
				})
			}
		}
	})

	t.Run("styled", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		for _, tc := range []struct {
			lang, mode string
			dark       bool
		}{
			{"ko", "dark", true},
			{"ko", "light", false},
			{"en", "dark", true},
			{"en", "light", false},
		} {
			name := fmt.Sprintf("brief-check-trials-styled-%s-%s-80x24", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				_, rows := sampleMaxWaysWithTrialBriefRows(tc.lang)
				out, top := renderBriefCheckCard(f, tc.lang, rows, 17)
				if top != 0 {
					t.Fatalf("%s scrolled top=%d, want 0", name, top)
				}
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled brief-check trials card missing ANSI sequences")
				}
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > 80 {
						t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, ansi.Strip(row))
					}
				}
				checkPartsGolden(t, name, out)
			})
		}
	})
}
