package parts

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestPlanChoiceCardBehavior(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			p := c.PlanChoice

			for _, field := range []string{
				p.Title, p.Auto, p.AutoHint, p.ChatGPT, p.Claude,
				p.InEffect, p.NotConnected, p.LastAnswered, p.Running, p.Reading, p.Keys,
				p.Changed, p.ChangedAuto, p.Unchanged, p.SignInNeeded, p.PlanStopped,
				p.Unavailable, p.Failed, p.Connected,
			} {
				if strings.TrimSpace(field) == "" {
					t.Fatalf("empty PlanChoice label in %q", lang)
				}
				lower := strings.ToLower(field)
				for _, bad := range []string{"엔진", "에이전트", "주인님", "비브", "engine"} {
					if strings.Contains(lower, bad) {
						t.Errorf("forbidden term %q in %q label %q", bad, lang, field)
					}
				}
			}

			for name, tmpl := range map[string]string{
				"LastAnswered": p.LastAnswered,
				"Changed":      p.Changed,
				"SignInNeeded": p.SignInNeeded,
				"PlanStopped":  p.PlanStopped,
				"Connected":    p.Connected,
			} {
				if strings.Count(tmpl, "%s") != 1 {
					t.Errorf("%s (%q) has %d %%s placeholders, want 1", name, lang, strings.Count(tmpl, "%s"))
				}
			}

			for name, line := range map[string]string{
				"Changed":      fmt.Sprintf(p.Changed, "ChatGPT"),
				"ChangedAuto":  p.ChangedAuto,
				"Unchanged":    p.Unchanged,
				"SignInNeeded": fmt.Sprintf(p.SignInNeeded, "ChatGPT"),
				"PlanStopped":  fmt.Sprintf(p.PlanStopped, "ChatGPT"),
				"Unavailable":  p.Unavailable,
				"Failed":       p.Failed,
				"Connected":    fmt.Sprintf(p.Connected, "ChatGPT"),
			} {
				if w := 4 + ansi.StringWidth(line); w > 80 {
					t.Errorf("%s (%q) notice exceeds 80 cols (%d): %q", name, lang, w, line)
				}
			}

			foundModel := false
			for _, cmd := range Commands(lang) {
				if cmd.Name == "/model" {
					foundModel = true
					if strings.TrimSpace(cmd.Description) == "" {
						t.Errorf("/model description is empty in %q", lang)
					}
				}
			}
			if !foundModel {
				t.Errorf("/model missing from Commands(%q)", lang)
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			both := map[string]bool{"openai": true, "anthropic": true}

			autoOut := ansi.Strip(strings.Join(PlanChoiceCard(f, PlanChoiceState{
				Selected:     0,
				InEffect:     "auto",
				SignedIn:     both,
				LastAnswered: "openai",
			}), "\n"))
			for _, want := range []string{
				p.Title, "/model", fmt.Sprintf(p.LastAnswered, "ChatGPT"),
				"▸ ● " + p.Auto, "✓ " + p.InEffect, p.AutoHint,
				p.ChatGPT, p.Claude, p.Keys,
			} {
				if !strings.Contains(autoOut, want) {
					t.Errorf("auto card missing %q:\n%s", want, autoOut)
				}
			}

			readingOut := ansi.Strip(strings.Join(PlanChoiceCard(f, PlanChoiceState{
				Selected: 0,
				Reading:  true,
				SignedIn: both,
			}), "\n"))
			if !strings.Contains(readingOut, p.Reading) {
				t.Errorf("reading card missing %q:\n%s", p.Reading, readingOut)
			}
			if strings.Contains(readingOut, "✓ "+p.InEffect) {
				t.Errorf("reading card should omit active mark when InEffect is empty:\n%s", readingOut)
			}

			unconnRunning := ansi.Strip(strings.Join(PlanChoiceCard(f, PlanChoiceState{
				Selected:     2,
				InEffect:     "chatgpt",
				SignedIn:     map[string]bool{"openai": true, "anthropic": false},
				LastAnswered: "openai",
				Running:      true,
			}), "\n"))
			for _, want := range []string{"▸ ● " + p.Claude, p.NotConnected, "✓ " + p.InEffect, p.Running} {
				if !strings.Contains(unconnRunning, want) {
					t.Errorf("disconnected/running card missing %q:\n%s", want, unconnRunning)
				}
			}

			for _, badSel := range []int{-5, 99} {
				rows := PlanChoiceCard(f, PlanChoiceState{Selected: badSel, InEffect: "auto", SignedIn: both})
				if len(rows) == 0 {
					t.Fatalf("clamped Selected=%d returned empty card", badSel)
				}
			}

			active := f
			active.ControlActive = true
			activeOut := ansi.Strip(strings.Join(PlanChoiceCard(active, PlanChoiceState{
				Selected: 0, InEffect: "auto", SignedIn: both,
			}), "\n"))
			if !strings.Contains(activeOut, c.StopControl) {
				t.Errorf("ControlActive card missing %q:\n%s", c.StopControl, activeOut)
			}

			tiny := Frame{Layout: Measure(52, 12), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			for _, st := range []PlanChoiceState{
				{Selected: 0, InEffect: "auto", SignedIn: both},
				{Selected: 2, InEffect: "claude", SignedIn: both},
				{Selected: 0, Reading: true, SignedIn: both},
			} {
				rows := PlanChoiceCard(tiny, st)
				if len(rows) != 2 {
					t.Fatalf("tiny PlanChoiceCard got %d rows, want 2", len(rows))
				}
				for _, r := range rows {
					plain := ansi.Strip(r)
					if n := ansi.StringWidth(plain); n > 52 {
						t.Errorf("tiny PlanChoiceCard overflow (%d > 52): %q", n, plain)
					}
					if strings.HasSuffix(plain, " ") {
						t.Errorf("tiny PlanChoiceCard trailing space: %q", plain)
					}
				}
			}
			tinyActive := tiny
			tinyActive.ControlActive = true
			if got := ansi.Strip(strings.Join(PlanChoiceCard(tinyActive, PlanChoiceState{Selected: 0, SignedIn: both}), "\n")); !strings.Contains(got, c.StopControl) {
				t.Errorf("tiny ControlActive card missing %q:\n%s", c.StopControl, got)
			}
		})
	}
}

func TestPlanChoiceGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	both := map[string]bool{"openai": true, "anthropic": true}
	baseState := PlanChoiceState{
		Selected:     0,
		InEffect:     "auto",
		SignedIn:     both,
		LastAnswered: "openai",
	}

	checkRows := func(t *testing.T, w int, out string) {
		t.Helper()
		for i, row := range strings.Split(out, "\n") {
			plain := ansi.Strip(row)
			if n := ansi.StringWidth(plain); n > w {
				t.Errorf("row %d exceeds %d cells (%d): %q", i+1, w, n, plain)
			}
			if strings.HasSuffix(plain, " ") {
				t.Errorf("row %d has trailing space: %q", i+1, plain)
			}
		}
	}

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			for _, w := range []int{64, 80, 120} {
				name := fmt.Sprintf("plan-choice-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					out := ansi.Strip(strings.Join(PlanChoiceCard(f, baseState), "\n"))
					checkRows(t, w, out)
					checkPartsGolden(t, name, out)
				})
			}

			name := fmt.Sprintf("plan-choice-states-%s-80", lang)
			t.Run(name, func(t *testing.T) {
				f := Frame{Layout: Measure(80, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				tiny := Frame{Layout: Measure(52, 12), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				blocks := []string{
					strings.Join(PlanChoiceCard(f, PlanChoiceState{
						Selected: 0, Reading: true, SignedIn: both,
					}), "\n"),
					strings.Join(PlanChoiceCard(f, PlanChoiceState{
						Selected: 2, InEffect: "chatgpt",
						SignedIn:     map[string]bool{"openai": true, "anthropic": false},
						LastAnswered: "openai",
					}), "\n"),
					strings.Join(PlanChoiceCard(f, PlanChoiceState{
						Selected: 2, InEffect: "claude",
						SignedIn:     both,
						LastAnswered: "anthropic",
						Running:      true,
					}), "\n"),
					strings.Join(PlanChoiceCard(tiny, PlanChoiceState{
						Selected: 2, InEffect: "claude", SignedIn: both,
					}), "\n"),
					strings.Join(PlanChoiceCard(tiny, PlanChoiceState{
						Selected: 0, Reading: true, SignedIn: both,
					}), "\n"),
				}
				out := ansi.Strip(strings.Join(blocks, "\n\n"))
				checkRows(t, 80, out)
				checkPartsGolden(t, name, out)
			})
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
			name := fmt.Sprintf("plan-choice-styled-%s-%s-80", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				out := strings.Join(PlanChoiceCard(f, baseState), "\n")
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled plan-choice card missing ANSI color sequences")
				}
				checkRows(t, 80, out)
				checkPartsGolden(t, name, out)
			})
		}
	})
}
