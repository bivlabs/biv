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

func TestFooterNotKeptMarkBehavior(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC)
	reset := now.Add(3 * time.Hour)
	turn := &p.Turn{StartedAt: now.Add(-12 * time.Second)}

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			mark := c.Footer.NotKept
			planMark := c.Footer.Planning
			if strings.TrimSpace(mark) == "" {
				t.Fatalf("Footer.NotKept is empty for %q", lang)
			}
			for _, bad := range []string{"모드", "시크릿", "임시", "엔진", "에이전트", "주인님", "비브", "mode", "incognito", "ephemeral", "private"} {
				if strings.Contains(strings.ToLower(mark), bad) {
					t.Errorf("Footer.NotKept contains forbidden term %q: %q", bad, mark)
				}
			}

			for _, planning := range []bool{false, true} {
				base := Frame{
					Layout:   Measure(80, 24),
					Copy:     c,
					Theme:    theme.Resolve(colorprofile.ASCII, true),
					Started:  true,
					Planning: planning,
				}
				for _, row := range planningFooterRows(base, lang, now) {
					if strings.Contains(ansi.Strip(row), mark) {
						t.Errorf("inactive NotKept (planning=%v) unexpectedly contained %q: %q", planning, mark, ansi.Strip(row))
					}
				}
			}

			for _, planning := range []bool{false, true} {
				for _, width := range []int{64, 80, 120} {
					f := Frame{
						Layout:   Measure(width, 24),
						Copy:     c,
						Theme:    theme.Resolve(colorprofile.ASCII, true),
						Started:  true,
						Planning: planning,
						NotKept:  true,
						Readings: []Reading{{
							Provider:   "openai",
							Subscribed: true,
							Windows:    []p.QuotaWindow{{Provider: "openai", Window: "five_hour", UsedPercent: 35, ResetsAt: &reset}},
						}},
					}
					for i, row := range planningFooterRows(f, lang, now) {
						plain := ansi.Strip(row)
						if n := ansi.StringWidth(plain); n != width {
							t.Errorf("%dx24 (planning=%v) row %d width = %d, want %d: %q", width, planning, i+1, n, width, plain)
						}
						if !strings.Contains(plain, " · "+mark) {
							t.Errorf("%dx24 (planning=%v) row %d missing NotKept mark %q: %q", width, planning, i+1, mark, plain)
						}
						if planning && !strings.Contains(plain, " · "+planMark) {
							t.Errorf("%dx24 (planning=true) row %d missing Planning mark %q: %q", width, i+1, planMark, plain)
						}
					}
				}
			}

			for _, planning := range []bool{false, true} {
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
						Planning: planning,
						NotKept:  true,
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
							t.Errorf("%s (planning=%v) row %d differs from truecolor-dark:\ngot:  %q\nwant: %q", prof.name, planning, i+1, plain[i], ref[i])
						}
					}
				}
			}

			darkF := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.TrueColor, true), Started: true, Planning: true, NotKept: true}
			darkFoot := darkF.Footer("bookshop", false, turn, now)
			if !strings.Contains(darkFoot, "38;2;235;192;91;48;2;33;33;36m"+mark) {
				t.Errorf("dark styled footer missing calm Warn tone on Bar for %q: %q", mark, darkFoot)
			}
			if !strings.Contains(darkFoot, "38;2;139;180;217;48;2;33;33;36m"+planMark) {
				t.Errorf("dark styled footer missing calm Info tone on Bar for %q: %q", planMark, darkFoot)
			}
			lightF := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.TrueColor, false), Started: true, Planning: true, NotKept: true}
			lightFoot := lightF.Footer("bookshop", false, turn, now)
			if !strings.Contains(lightFoot, "38;2;156;95;14;48;2;246;246;246m"+mark) {
				t.Errorf("light styled footer missing calm Warn tone on Bar for %q: %q", mark, lightFoot)
			}
			if !strings.Contains(lightFoot, "38;2;63;98;128;48;2;246;246;246m"+planMark) {
				t.Errorf("light styled footer missing calm Info tone on Bar for %q: %q", planMark, lightFoot)
			}
		})
	}
}

func TestFooterNotKeptGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC)

	variants := []struct {
		prefix   string
		planning bool
	}{
		{"footer-not-kept", false},
		{"footer-planning-not-kept", true},
	}

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, v := range variants {
			for _, lang := range []string{"ko", "en"} {
				for _, width := range []int{64, 80} {
					name := fmt.Sprintf("%s-%s-%dx24", v.prefix, lang, width)
					t.Run(name, func(t *testing.T) {
						f := Frame{
							Layout:   Measure(width, 24),
							Copy:     Words(lang),
							Theme:    theme.Resolve(colorprofile.ASCII, true),
							Started:  true,
							Planning: v.planning,
							NotKept:  true,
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
		}
	})

	t.Run("styled", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		for _, v := range variants {
			for _, tc := range []struct {
				lang, mode string
				dark       bool
			}{
				{"ko", "dark", true},
				{"ko", "light", false},
				{"en", "dark", true},
				{"en", "light", false},
			} {
				name := fmt.Sprintf("%s-styled-%s-%s-80x24", v.prefix, tc.mode, tc.lang)
				t.Run(name, func(t *testing.T) {
					t.Setenv("BIV_THEME", tc.mode)
					f := Frame{
						Layout:   Measure(80, 24),
						Copy:     Words(tc.lang),
						Theme:    theme.Resolve(colorprofile.TrueColor, tc.dark),
						Started:  true,
						Planning: v.planning,
						NotKept:  true,
					}
					rows := planningFooterRows(f, tc.lang, now)
					out := strings.Join(rows, "\n")
					if !strings.Contains(out, "\x1b[") {
						t.Fatal("styled footer missing ANSI sequences")
					}
					for i, row := range rows {
						if n := ansi.StringWidth(row); n != 80 {
							t.Errorf("row %d width = %d, want 80: %q", i+1, n, ansi.Strip(row))
						}
					}
					checkPartsGolden(t, name, out)
				})
			}
		}
	})
}
