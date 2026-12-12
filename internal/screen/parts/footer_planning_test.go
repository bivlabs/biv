package parts

import (
	"fmt"
	"strings"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func planningFooterRows(f Frame, lang string, now time.Time) []string {
	turn := &p.Turn{StartedAt: now.Add(-12 * time.Second)}
	waitStatus := "? Waiting for your answer"
	if lang == "ko" {
		waitStatus = "? 답변 기다리는 중"
	}
	return []string{
		f.Footer("bookshop", false, nil, now),
		f.Footer("bookshop", false, turn, now),
		f.GateFooter(waitStatus, f.GateKeys(false), now),
	}
}

func TestFooterPlanningMarkBehavior(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC)
	reset := now.Add(3 * time.Hour)
	turn := &p.Turn{StartedAt: now.Add(-12 * time.Second)}

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			mark := c.Footer.Planning
			if strings.TrimSpace(mark) == "" {
				t.Fatalf("Footer.Planning is empty for %q", lang)
			}
			for _, bad := range []string{"모드", "엔진", "에이전트", "주인님", "비브", "mode", "Mode"} {
				if strings.Contains(mark, bad) {
					t.Errorf("Footer.Planning contains forbidden term %q: %q", bad, mark)
				}
			}

			base := Frame{
				Layout:  Measure(80, 24),
				Copy:    c,
				Theme:   theme.Resolve(colorprofile.ASCII, true),
				Started: true,
			}
			for _, row := range planningFooterRows(base, lang, now) {
				if strings.Contains(ansi.Strip(row), mark) {
					t.Errorf("inactive footer unexpectedly contained %q: %q", mark, ansi.Strip(row))
				}
			}

			for _, width := range []int{64, 80, 120} {
				f := Frame{
					Layout:   Measure(width, 24),
					Copy:     c,
					Theme:    theme.Resolve(colorprofile.ASCII, true),
					Started:  true,
					Planning: true,
					Readings: []Reading{{
						Provider:   "openai",
						Subscribed: true,
						Windows:    []p.QuotaWindow{{Provider: "openai", Window: "five_hour", UsedPercent: 35, ResetsAt: &reset}},
					}},
				}
				for i, row := range planningFooterRows(f, lang, now) {
					plain := ansi.Strip(row)
					if n := ansi.StringWidth(plain); n != width {
						t.Errorf("%dx24 row %d width = %d, want %d: %q", width, i+1, n, width, plain)
					}
					if !strings.Contains(plain, " · "+mark) {
						t.Errorf("%dx24 row %d missing planning mark %q: %q", width, i+1, mark, plain)
					}
				}
			}

			var ref []string
			for _, prof := range []struct {
				name string
				p    colorprofile.Profile
				dark bool
			}{
				{"truecolor-dark", colorprofile.TrueColor, true},
				{"truecolor-light", colorprofile.TrueColor, false},
				{"ansi256-dark", colorprofile.ANSI256, true},
				{"ansi-dark", colorprofile.ANSI, true},
				{"ascii", colorprofile.ASCII, true},
			} {
				f := Frame{
					Layout:   Measure(80, 24),
					Copy:     c,
					Theme:    theme.Resolve(prof.p, prof.dark),
					Started:  true,
					Planning: true,
				}
				rows := planningFooterRows(f, lang, now)
				plain := make([]string, len(rows))
				for i, r := range rows {
					plain[i] = ansi.Strip(r)
				}
				if ref == nil {
					ref = plain
					continue
				}
				for i := range ref {
					if plain[i] != ref[i] {
						t.Errorf("%s row %d text differs from truecolor-dark:\ngot:  %q\nwant: %q", prof.name, i+1, plain[i], ref[i])
					}
				}
			}

			darkF := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.TrueColor, true), Started: true, Planning: true}
			darkFoot := darkF.Footer("bookshop", false, turn, now)
			if !strings.Contains(darkFoot, "38;2;139;180;217;48;2;33;33;36m"+mark) {
				t.Errorf("dark styled footer missing calm Info tone on Bar for %q: %q", mark, darkFoot)
			}
			lightF := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.TrueColor, false), Started: true, Planning: true}
			lightFoot := lightF.Footer("bookshop", false, turn, now)
			if !strings.Contains(lightFoot, "38;2;63;98;128;48;2;246;246;246m"+mark) {
				t.Errorf("light styled footer missing calm Info tone on Bar for %q: %q", mark, lightFoot)
			}
		})
	}
}

func TestFooterPlanningGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC)

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			for _, width := range []int{64, 80} {
				name := fmt.Sprintf("footer-planning-%s-%dx24", lang, width)
				t.Run(name, func(t *testing.T) {
					f := Frame{
						Layout:   Measure(width, 24),
						Copy:     Words(lang),
						Theme:    theme.Resolve(colorprofile.ASCII, true),
						Started:  true,
						Planning: true,
					}
					rows := planningFooterRows(f, lang, now)
					for i, row := range rows {
						plain := ansi.Strip(row)
						if n := ansi.StringWidth(plain); n != width {
							t.Errorf("row %d width = %d, want %d: %q", i+1, n, width, plain)
						}
						rows[i] = strings.TrimRight(plain, " ")
					}
					checkPartsGolden(t, name, strings.Join(rows, "\n"))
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
			name := fmt.Sprintf("footer-planning-styled-%s-%s-80x24", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{
					Layout:   Measure(80, 24),
					Copy:     Words(tc.lang),
					Theme:    theme.Resolve(colorprofile.TrueColor, tc.dark),
					Started:  true,
					Planning: true,
				}
				rows := planningFooterRows(f, tc.lang, now)
				out := strings.Join(rows, "\n")
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled planning footer missing ANSI sequences")
				}
				for i, row := range rows {
					if n := ansi.StringWidth(row); n != 80 {
						t.Errorf("row %d width = %d, want 80: %q", i+1, n, ansi.Strip(row))
					}
				}
				checkPartsGolden(t, name, out)
			})
		}
	})
}
