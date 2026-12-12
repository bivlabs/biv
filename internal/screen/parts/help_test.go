package parts

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestHelpCopyDerived(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			h := c.HelpView
			cmds := Commands(lang)

			checkText := func(label string) {
				t.Helper()
				if strings.TrimSpace(label) == "" {
					t.Fatalf("empty HelpView label in %q", lang)
				}
				for _, bad := range []string{"엔진", "에이전트", "주인님", "비브"} {
					if strings.Contains(label, bad) {
						t.Errorf("forbidden term %q in %q label %q", bad, lang, label)
					}
				}
			}
			checkText(h.TryHeading)
			checkText(h.KeysHeading)
			checkText(h.SayHeading)
			checkText(h.CommandsHeading)
			checkText(h.MentionKey.Key)
			checkText(h.MentionKey.Desc)
			if len(h.Examples) < 3 || len(h.Examples) > 4 {
				t.Fatalf("Examples count = %d, want 3 or 4", len(h.Examples))
			}
			for _, ex := range h.Examples {
				checkText(ex)
			}
			if len(h.KeyGroups) == 0 {
				t.Fatal("KeyGroups is empty")
			}
			escRows := 0
			for _, g := range h.KeyGroups {
				checkText(g.Title)
				if len(g.Rows) == 0 {
					t.Fatalf("empty key group %q", g.Title)
				}
				for _, r := range g.Rows {
					checkText(r.Key)
					checkText(r.Desc)
					if r.EscHint {
						escRows++
					}
				}
			}
			if escRows != 1 {
				t.Fatalf("EscHint rows = %d, want 1", escRows)
			}
			if len(h.SayItems) == 0 {
				t.Fatal("SayItems is empty")
			}
			for _, item := range h.SayItems {
				checkText(item.Phrase)
				checkText(item.Desc)
			}

			for _, sz := range [][2]int{{52, 12}, {80, 10}, {48, 12}} {
				tiny := Frame{Layout: Measure(sz[0], sz[1]), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
				if got := HelpRows(tiny, HelpState{Commands: cmds}); len(got) != 0 {
					t.Errorf("Tiny %dx%d HelpRows returned %d rows, want nil", sz[0], sz[1], len(got))
				}
			}

			f80 := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			rows80 := HelpRows(f80, HelpState{Commands: cmds})
			joined80 := ansi.Strip(strings.Join(rows80, "\n"))

			posTry := strings.Index(joined80, h.TryHeading)
			posKeys := strings.Index(joined80, h.KeysHeading)
			posSay := strings.Index(joined80, h.SayHeading)
			posCmds := strings.Index(joined80, h.CommandsHeading)
			if posTry < 0 || posKeys <= posTry || posSay <= posKeys || posCmds <= posSay {
				t.Errorf("parts out of order: try=%d keys=%d say=%d cmds=%d", posTry, posKeys, posSay, posCmds)
			}
			for _, ex := range h.Examples {
				if !strings.Contains(joined80, ex) {
					t.Errorf("missing example %q", ex)
				}
			}
			for _, g := range h.KeyGroups {
				if !strings.Contains(joined80, g.Title) {
					t.Errorf("missing key group %q", g.Title)
				}
				for _, r := range g.Rows {
					if !strings.Contains(joined80, r.Key) {
						t.Errorf("missing key %q", r.Key)
					}
				}
			}
			for _, item := range h.SayItems {
				if !strings.Contains(joined80, item.Phrase) {
					t.Errorf("missing say phrase %q", item.Phrase)
				}
			}
			for _, cmd := range cmds {
				if !strings.Contains(joined80, cmd.Name) {
					t.Errorf("missing command %q", cmd.Name)
				}
			}
			if strings.Contains(joined80, h.MentionKey.Desc) {
				t.Errorf("default HelpRows unexpectedly included MentionKey %q", h.MentionKey.Desc)
			}

			withMention := ansi.Strip(strings.Join(HelpRows(f80, HelpState{Commands: cmds, ShowMention: true}), "\n"))
			if !strings.Contains(withMention, h.MentionKey.Desc) {
				t.Errorf("ShowMention=true missing MentionKey %q", h.MentionKey.Desc)
			}

			active := f80
			active.ControlActive = true
			activeText := ansi.Strip(strings.Join(HelpRows(active, HelpState{Commands: cmds}), "\n"))
			wantStop := strings.TrimPrefix(c.StopControl, "Esc ")
			if !strings.Contains(activeText, wantStop) {
				t.Errorf("ControlActive Esc row missing %q", wantStop)
			}
			if strings.Contains(activeText, "Esc Esc") {
				t.Errorf("ControlActive Esc row doubled Esc prefix")
			}

			noCmds := ansi.Strip(strings.Join(HelpRows(f80, HelpState{}), "\n"))
			if strings.Contains(noCmds, "\n  "+h.CommandsHeading) {
				t.Errorf("empty Commands still rendered %q heading", h.CommandsHeading)
			}

			f120 := Frame{Layout: Measure(120, 36), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			rows120 := HelpRows(f120, HelpState{Commands: cmds})
			if len(rows120) >= len(rows80) {
				t.Errorf("expected two-column 120-col help (%d rows) to be shorter than 80-col (%d rows)", len(rows120), len(rows80))
			}
		})
	}
}

func TestHelpGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			cmds := Commands(lang)
			for _, w := range []int{64, 80, 120} {
				name := fmt.Sprintf("help-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 36), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					rows := HelpRows(f, HelpState{Commands: cmds})
					for i, row := range rows {
						plain := ansi.Strip(row)
						if n := ansi.StringWidth(plain); n > w {
							t.Errorf("row %d exceeds %d cells (%d): %q", i+1, w, n, plain)
						}
						if strings.HasSuffix(plain, " ") {
							t.Errorf("row %d has trailing space: %q", i+1, plain)
						}
					}
					checkPartsGolden(t, name, ansi.Strip(strings.Join(rows, "\n")))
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
			name := fmt.Sprintf("help-styled-%s-%s-80", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 36), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				rows := HelpRows(f, HelpState{Commands: Commands(tc.lang)})
				out := strings.Join(rows, "\n")
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled help missing ANSI color sequences")
				}
				for i, row := range rows {
					plain := ansi.Strip(row)
					if n := ansi.StringWidth(plain); n > 80 {
						t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, plain)
					}
					if strings.HasSuffix(plain, " ") {
						t.Errorf("row %d has trailing space: %q", i+1, plain)
					}
				}
				checkPartsGolden(t, name, out)
			})
		}
	})
}
