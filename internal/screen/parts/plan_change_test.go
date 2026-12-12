package parts

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestPlanChangeCardBehavior(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			p := c.PlanChange

			for _, field := range []string{
				p.Title, p.TitleFallback, p.Body, p.BodyFallback,
				p.CopyPrompt, p.Copied, p.CopyFailed,
				p.CopyKey, p.CopyAgain, p.TinyCopy, p.TinyCopied,
			} {
				if strings.TrimSpace(field) == "" {
					t.Fatalf("empty PlanChange label in %q", lang)
				}
				lower := strings.ToLower(field)
				for _, bad := range []string{"엔진", "에이전트", "주인님", "비브", "$", "₩", "€", "£", "¥", "가격", "요금", "청구", "price", "bill"} {
					if strings.Contains(lower, bad) {
						t.Errorf("forbidden term %q in %q label %q", bad, lang, field)
					}
				}
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			addr := "https://chatgpt.com/upgrade"

			idle := ansi.Strip(strings.Join(PlanChangeCard(f, PlanChangeState{Provider: "openai", Address: addr}), "\n"))
			for _, want := range []string{fmt.Sprintf(p.Title, "ChatGPT"), addr, p.CopyKey, c.Usage.Close} {
				if !strings.Contains(idle, want) {
					t.Errorf("idle card missing %q:\n%s", want, idle)
				}
			}

			copied := ansi.Strip(strings.Join(PlanChangeCard(f, PlanChangeState{Provider: "anthropic", Address: "https://claude.ai/upgrade", Copied: true}), "\n"))
			for _, want := range []string{fmt.Sprintf(p.Title, "Claude"), "✓ " + p.Copied, p.CopyAgain} {
				if !strings.Contains(copied, want) {
					t.Errorf("copied card missing %q:\n%s", want, copied)
				}
			}

			failed := ansi.Strip(strings.Join(PlanChangeCard(f, PlanChangeState{Provider: "openai", Address: addr, CopyFailed: true}), "\n"))
			if !strings.Contains(failed, "! ") || !strings.Contains(failed, p.CopyKey) {
				t.Errorf("copy-failed card missing ! mark or copy key:\n%s", failed)
			}

			noAddr := ansi.Strip(strings.Join(PlanChangeCard(f, PlanChangeState{Provider: "openai", Address: "bad\nurl"}), "\n"))
			if strings.Contains(noAddr, p.CopyKey) {
				t.Errorf("invalid address card should omit copy key:\n%s", noAddr)
			}

			active := f
			active.ControlActive = true
			activeOut := ansi.Strip(strings.Join(PlanChangeCard(active, PlanChangeState{Provider: "openai", Address: addr}), "\n"))
			if !strings.Contains(activeOut, c.StopControl) {
				t.Errorf("ControlActive card missing %q:\n%s", c.StopControl, activeOut)
			}

			t.Setenv("NO_COLOR", "")
			styled := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.TrueColor, true)}
			styledOut := strings.Join(PlanChangeCard(styled, PlanChangeState{Provider: "openai", Address: addr}), "\n")
			if !strings.Contains(styledOut, "\x1b]8;;"+addr) {
				t.Errorf("styled card missing OSC-8 hyperlink for %q", addr)
			}
			t.Setenv("NO_COLOR", "1")

			tiny := Frame{Layout: Measure(52, 12), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			for _, st := range []PlanChangeState{
				{Provider: "openai", Address: addr},
				{Provider: "openai", Address: addr, Copied: true},
				{Provider: "openai"},
			} {
				rows := PlanChangeCard(tiny, st)
				if len(rows) != 2 {
					t.Fatalf("tiny PlanChangeCard got %d rows, want 2", len(rows))
				}
				for _, r := range rows {
					if n := ansi.StringWidth(ansi.Strip(r)); n > 52 {
						t.Errorf("tiny PlanChangeCard overflow (%d > 52): %q", n, ansi.Strip(r))
					}
				}
			}
		})
	}
}

func TestPlanChangeGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	idleState := PlanChangeState{Provider: "openai", Address: "https://chatgpt.com/upgrade"}

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			for _, w := range []int{64, 80, 120} {
				name := fmt.Sprintf("plan-change-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					out := ansi.Strip(strings.Join(PlanChangeCard(f, idleState), "\n"))
					for i, row := range strings.Split(out, "\n") {
						if n := ansi.StringWidth(row); n > w {
							t.Errorf("row %d exceeds %d cells (%d): %q", i+1, w, n, row)
						}
						if strings.HasSuffix(row, " ") {
							t.Errorf("row %d has trailing space: %q", i+1, row)
						}
					}
					checkPartsGolden(t, name, out)
				})
			}

			name := fmt.Sprintf("plan-change-states-%s-80", lang)
			t.Run(name, func(t *testing.T) {
				f := Frame{Layout: Measure(80, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				tiny := Frame{Layout: Measure(52, 12), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				blocks := []string{
					strings.Join(PlanChangeCard(f, PlanChangeState{Provider: "anthropic", Address: "https://claude.ai/upgrade", Copied: true}), "\n"),
					strings.Join(PlanChangeCard(f, PlanChangeState{Provider: "openai", Address: "https://chatgpt.com/upgrade", CopyFailed: true}), "\n"),
					strings.Join(PlanChangeCard(tiny, PlanChangeState{Provider: "openai", Address: "https://chatgpt.com/upgrade"}), "\n"),
					strings.Join(PlanChangeCard(tiny, PlanChangeState{Provider: "openai", Address: "https://chatgpt.com/upgrade", Copied: true}), "\n"),
				}
				out := ansi.Strip(strings.Join(blocks, "\n\n"))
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
			name := fmt.Sprintf("plan-change-styled-%s-%s-80", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				out := strings.Join(PlanChangeCard(f, idleState), "\n")
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled plan-change card missing ANSI color sequences")
				}
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(ansi.Strip(row)); n > 80 {
						t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, ansi.Strip(row))
					}
				}
				checkPartsGolden(t, name, out)
			})
		}
	})
}
