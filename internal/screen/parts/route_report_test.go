package parts

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func sampleRouteReports(lang string) []RouteReport {
	resetTonight := "23:55"
	resetTue := "Tue 20:55"
	if lang == "ko" {
		resetTue = "화요일 20:55"
	}
	return []RouteReport{
		{
			Asked:   "openai",
			Ran:     "anthropic",
			Model:   "Sonnet",
			Why:     RouteWhyPlanLow,
			ResetAt: resetTonight,
			Choices: []string{RouteChoiceWaitForReset},
		},
		{
			Asked:   "openai",
			Ran:     "anthropic",
			Why:     RouteWhyPlanStopped,
			ResetAt: resetTue,
			Choices: []string{RouteChoiceWaitForReset, RouteChoiceChangePlan},
		},
		{
			Asked:   "anthropic",
			Model:   "Opus",
			Why:     RouteWhyPlanStopped,
			Choices: []string{RouteChoiceWaitForReset, RouteChoiceUseOther, RouteChoiceChangePlan},
		},
		{
			Asked:   "anthropic",
			Why:     RouteWhySignedOut,
			Choices: []string{RouteChoiceSignIn, RouteChoiceUseOther},
		},
		{
			Why:     RouteWhySignedOut,
			Choices: []string{RouteChoiceSignIn},
		},
		{
			Asked:   "openai",
			Model:   "GPT-5",
			Why:     RouteWhyBothStopped,
			ResetAt: resetTonight,
			Choices: []string{RouteChoiceWaitForReset, RouteChoiceChangePlan},
		},
		{
			Asked:   "openai",
			Ran:     "openai",
			Why:     RouteWhyRetried,
			Retries: 2,
			Choices: []string{RouteChoiceTryLater, RouteChoiceUseOther},
		},
	}
}

func TestRouteReportBehavior(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			l := c.RouteReport

			for _, field := range []string{
				l.PlanLowMoved, l.PlanLowMovedOnly, l.PlanLowStopped, l.PlanLowStoppedPlain,
				l.PlanStoppedMoved, l.PlanStoppedMovedOnly, l.PlanStoppedHalted, l.PlanStoppedHaltedPlain,
				l.SignedOutMoved, l.SignedOutMovedOnly, l.SignedOutAsked, l.SignedOutModel, l.SignedOutNone,
				l.BothStoppedAsked, l.BothStoppedPlain,
				l.RetriedOnceOn, l.RetriedManyOn, l.RetriedOn, l.RetriedOnce, l.RetriedMany, l.RetriedPlain,
				l.FallbackRan, l.FallbackStopped,
				l.ChoiceWaitAt, l.ChoiceWait, l.ChoiceUseOther, l.ChoiceSignIn, l.ChoiceChangePlan, l.ChoiceTryLater,
			} {
				if field == "" {
					t.Fatalf("empty RouteReportLabels field in %q", lang)
				}
				lower := strings.ToLower(field)
				for _, bad := range []string{"엔진", "engine", "에이전트", "agent", "주인님", "비브", "$", "₩", "€", "£", "¥", "price", "bill"} {
					if strings.Contains(lower, bad) {
						t.Errorf("forbidden term %q in %q label %q", bad, lang, field)
					}
				}
			}

			f := Frame{Layout: Measure(120, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}

			if got := RouteReportNote(f, RouteReport{Asked: "openai", Ran: "openai"}); len(got) != 0 {
				t.Errorf("plain run RouteReportNote = %q, want nil", got)
			}

			cases := []struct {
				in   RouteReport
				mark string
				want string
			}{
				{
					RouteReport{Asked: "openai", Ran: "anthropic", Why: RouteWhyPlanLow},
					"· ",
					fmt.Sprintf(l.PlanLowMoved, "ChatGPT", "Claude"),
				},
				{
					RouteReport{Asked: "openai", Ran: "anthropic", Model: "Sonnet", Why: RouteWhyPlanLow},
					"· ",
					fmt.Sprintf(l.PlanLowMoved, "ChatGPT", "Claude (Sonnet)"),
				},
				{
					RouteReport{Asked: "openai", Why: RouteWhyPlanLow},
					"! ",
					fmt.Sprintf(l.PlanLowStopped, "ChatGPT"),
				},
				{
					RouteReport{Asked: "openai", Ran: "anthropic", Why: RouteWhyPlanStopped},
					"· ",
					fmt.Sprintf(l.PlanStoppedMoved, "ChatGPT", "Claude"),
				},
				{
					RouteReport{Asked: "anthropic", Model: "Opus", Why: RouteWhyPlanStopped},
					"! ",
					fmt.Sprintf(l.PlanStoppedHalted, "Claude (Opus)"),
				},
				{
					RouteReport{Asked: "anthropic", Why: RouteWhySignedOut},
					"! ",
					fmt.Sprintf(l.SignedOutAsked, "Claude"),
				},
				{
					RouteReport{Why: RouteWhySignedOut},
					"! ",
					l.SignedOutNone,
				},
				{
					RouteReport{Asked: "openai", Ran: "anthropic", Why: RouteWhySignedOut},
					"· ",
					fmt.Sprintf(l.SignedOutMoved, "ChatGPT", "Claude"),
				},
				{
					RouteReport{Asked: "openai", Model: "GPT-5", Why: RouteWhyBothStopped},
					"! ",
					fmt.Sprintf(l.BothStoppedAsked, "ChatGPT (GPT-5)"),
				},
				{
					RouteReport{Why: RouteWhyBothStopped},
					"! ",
					l.BothStoppedPlain,
				},
				{
					RouteReport{Asked: "openai", Ran: "openai", Why: RouteWhyRetried, Retries: 1},
					"! ",
					fmt.Sprintf(l.RetriedOnceOn, "ChatGPT"),
				},
				{
					RouteReport{Asked: "anthropic", Model: "Opus", Why: RouteWhyRetried, Retries: 3},
					"! ",
					fmt.Sprintf(l.RetriedManyOn, "Claude (Opus)", 3),
				},
				{
					RouteReport{Why: RouteWhyRetried, Retries: 2},
					"! ",
					fmt.Sprintf(l.RetriedMany, 2),
				},
			}
			for _, tc := range cases {
				got := ansi.Strip(strings.Join(RouteReportNote(f, tc.in), "\n"))
				if !strings.Contains(got, tc.mark+tc.want) {
					t.Errorf("RouteReportNote(%+v) = %q, want %q", tc.in, got, tc.mark+tc.want)
				}
			}

			withReset := ansi.Strip(strings.Join(RouteReportNote(f, RouteReport{
				Asked:   "openai",
				Why:     RouteWhyPlanStopped,
				ResetAt: "23:55",
				Choices: []string{RouteChoiceWaitForReset, RouteChoiceWaitForReset, "unknown_choice", RouteChoiceUseOther, RouteChoiceSignIn, RouteChoiceChangePlan, RouteChoiceTryLater},
			}), "\n"))
			if !strings.Contains(withReset, fmt.Sprintf(l.ChoiceWaitAt, "23:55")) {
				t.Errorf("missing ChoiceWaitAt:\n%s", withReset)
			}
			if !strings.Contains(withReset, l.ChoiceUseOther) || !strings.Contains(withReset, l.ChoiceSignIn) {
				t.Errorf("missing 2nd/3rd choices:\n%s", withReset)
			}
			if strings.Contains(withReset, l.ChoiceChangePlan) || strings.Contains(withReset, l.ChoiceTryLater) {
				t.Errorf("choices not capped at 3:\n%s", withReset)
			}

			noReset := ansi.Strip(strings.Join(RouteReportNote(f, RouteReport{
				Why:     RouteWhyBothStopped,
				Choices: []string{RouteChoiceWaitForReset, RouteChoiceChangePlan, RouteChoiceTryLater},
			}), "\n"))
			if !strings.Contains(noReset, l.ChoiceWait) || !strings.Contains(noReset, l.ChoiceChangePlan) || !strings.Contains(noReset, l.ChoiceTryLater) {
				t.Errorf("missing no-time wait/change_plan/try_later choices:\n%s", noReset)
			}

			styledF := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.TrueColor, true)}
			asciiF := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			for _, rep := range sampleRouteReports(lang) {
				gotStyled := ansi.Strip(strings.Join(RouteReportNote(styledF, rep), "\n"))
				gotASCII := ansi.Strip(strings.Join(RouteReportNote(asciiF, rep), "\n"))
				if gotStyled != gotASCII {
					t.Errorf("stripped styled != ASCII:\nstyled:\n%s\nascii:\n%s", gotStyled, gotASCII)
				}
			}

			for _, sz := range [][2]int{{52, 12}, {32, 10}, {24, 8}} {
				tiny := f
				tiny.Layout = Measure(sz[0], sz[1])
				for _, rep := range sampleRouteReports(lang) {
					rows := RouteReportNote(tiny, rep)
					if len(rows) == 0 || len(rows) > 2 {
						t.Errorf("Tiny %dx%d got %d rows, want 1..2", sz[0], sz[1], len(rows))
					}
					for _, row := range rows {
						if n := ansi.StringWidth(row); n > sz[0] {
							t.Errorf("Tiny %dx%d overflow (%d): %q", sz[0], sz[1], n, ansi.Strip(row))
						}
					}
				}
			}
		})
	}
}

func TestRouteReportGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")

	renderAll := func(f Frame, lang string) string {
		reports := sampleRouteReports(lang)
		blocks := make([]string, 0, len(reports))
		for _, rep := range reports {
			blocks = append(blocks, strings.Join(RouteReportNote(f, rep), "\n"))
		}
		return strings.Join(blocks, "\n\n")
	}

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			for _, w := range []int{64, 80, 120} {
				name := fmt.Sprintf("route-report-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					out := ansi.Strip(renderAll(f, lang))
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

			t.Run("route-report-tiny-"+lang+"-52", func(t *testing.T) {
				f := Frame{Layout: Measure(52, 12), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				out := ansi.Strip(renderAll(f, lang))
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > 52 {
						t.Errorf("row %d exceeds 52 cells (%d): %q", i+1, n, row)
					}
					if strings.HasSuffix(row, " ") {
						t.Errorf("row %d has trailing space: %q", i+1, row)
					}
				}
				checkPartsGolden(t, "route-report-tiny-"+lang+"-52", out)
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
			t.Setenv("BIV_THEME", tc.mode)
			name := fmt.Sprintf("route-report-styled-%s-%s-80", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				reps := sampleRouteReports(tc.lang)
				out := strings.Join([]string{
					strings.Join(RouteReportNote(f, reps[0]), "\n"),
					strings.Join(RouteReportNote(f, reps[2]), "\n"),
					strings.Join(RouteReportNote(f, reps[6]), "\n"),
				}, "\n\n")
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled output missing ANSI color sequences")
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
