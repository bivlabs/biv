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

func TestQuietLinesCopyDerived(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 6, 20, 55, 0, 0, time.UTC)

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			q := c.Quiet

			for _, field := range []string{
				q.RouteAsked, q.RouteLimit, q.RouteLimitShort, q.RouteDefault,
				q.AccountExpired,
			} {
				if field == "" {
					t.Fatalf("empty QuietLine label in %q", lang)
				}
				lower := strings.ToLower(field)
				for _, bad := range []string{"엔진", "에이전트", "주인님", "비브", "$", "₩", "€", "£", "¥"} {
					if strings.Contains(lower, bad) {
						t.Errorf("forbidden term %q in %q label %q", bad, lang, field)
					}
				}
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}

			if got := RouteNoticeLine(f, RouteNotice{Reason: "asked"}); got != "" {
				t.Errorf("empty provider RouteNoticeLine = %q, want empty", got)
			}
			for _, tc := range []struct {
				provider, display, reason, tmpl string
			}{
				{"anthropic", "Claude", "asked", q.RouteAsked},
				{"Claude", "Claude", "asked", q.RouteAsked},
				{"openai", "ChatGPT", "limit", q.RouteLimit},
				{"ChatGPT", "ChatGPT", "", q.RouteDefault},
			} {
				got := ansi.Strip(RouteNoticeLine(f, RouteNotice{Provider: tc.provider, Reason: tc.reason}))
				want := fmt.Sprintf(tc.tmpl, tc.display)
				if !strings.Contains(got, want) {
					t.Errorf("RouteNoticeLine(%+v) = %q, want %q", tc, got, want)
				}
			}

			narrow := f
			narrow.Layout = Measure(64, 24)
			gotNarrowLimit := ansi.Strip(RouteNoticeLine(narrow, RouteNotice{Provider: "openai", Reason: "limit"}))
			wantNarrowLimit := fmt.Sprintf(q.RouteLimitShort, "ChatGPT")
			if !strings.Contains(gotNarrowLimit, wantNarrowLimit) || strings.Contains(gotNarrowLimit, "…") {
				t.Errorf("64-col limit RouteNoticeLine = %q, want clean short %q without ellipsis", gotNarrowLimit, wantNarrowLimit)
			}

			choiceIn := ansi.Strip(AccountChoiceRow(f, PlanAccount{Provider: "openai", Label: "ex•••@example.com", State: p.SignedIn}, "", true))
			if !strings.Contains(choiceIn, "ChatGPT") || !strings.Contains(choiceIn, "ex•••@example.com") {
				t.Errorf("signed-in AccountChoiceRow = %q", choiceIn)
			}
			choiceExp := ansi.Strip(AccountChoiceRow(f, PlanAccount{Provider: "anthropic", Label: "ad•••@example.org", State: p.Expired}, "", false))
			if !strings.Contains(choiceExp, "Claude") || !strings.Contains(choiceExp, "ad•••@example.org") || !strings.Contains(choiceExp, "! "+q.AccountExpired) {
				t.Errorf("expired AccountChoiceRow = %q, want ! %q", choiceExp, q.AccountExpired)
			}
			choiceOut := ansi.Strip(AccountChoiceRow(f, PlanAccount{Provider: "openai", Label: "stale@example.com", State: p.SignedOut}, "", false))
			if strings.Contains(choiceOut, "stale@example.com") || !strings.Contains(choiceOut, "ChatGPT") {
				t.Errorf("signed-out AccountChoiceRow = %q, must hide stale label", choiceOut)
			}

			reset := now.Add(3 * time.Hour)
			wins := []p.QuotaWindow{{Provider: "openai", Window: "five_hour", UsedPercent: 25, ResetsAt: &reset}}
			plain := strings.Join(f.UsageRows([]string{"openai"}, wins, "openai", now), "\n")
			withEmpty := strings.Join(UsageRowsWithAccounts(f, []string{"openai"}, map[string]string{"openai": ""}, wins, "openai", now), "\n")
			if plain != withEmpty {
				t.Errorf("empty account label altered UsageRows:\ngot:\n%s\nwant:\n%s", withEmpty, plain)
			}
			withAcct := ansi.Strip(strings.Join(UsageRowsWithAccounts(f, []string{"openai"}, map[string]string{"openai": "ex•••@example.com"}, wins, "openai", now), "\n"))
			if !strings.Contains(withAcct, "ex•••@example.com") || !strings.Contains(withAcct, "ChatGPT") {
				t.Errorf("UsageRowsWithAccounts missing masked label:\n%s", withAcct)
			}

			plainSignIn := SignInAccountRow(f, "ChatGPT plan", "", true)
			if strings.Contains(ansi.Strip(plainSignIn), "·") {
				t.Errorf("empty account SignInAccountRow added separator: %q", ansi.Strip(plainSignIn))
			}
			acctSignIn := ansi.Strip(SignInAccountRow(f, "ChatGPT plan", "ex•••@example.com", true))
			if !strings.Contains(acctSignIn, "ex•••@example.com") {
				t.Errorf("SignInAccountRow missing masked label: %q", acctSignIn)
			}
		})
	}
}

func TestQuietLinesGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 6, 20, 55, 0, 0, time.UTC)
	reset5h := now.Add(3 * time.Hour)
	resetWk := now.Add(48 * time.Hour)
	windows := []p.QuotaWindow{
		{Provider: "openai", Window: "five_hour", UsedPercent: 25, ResetsAt: &reset5h},
		{Provider: "openai", Window: "seven_day", UsedPercent: 32, ResetsAt: &resetWk},
	}

	t.Run("no-color-existing", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			name := fmt.Sprintf("quiet-lines-%s-80", lang)
			t.Run(name, func(t *testing.T) {
				f := Frame{Layout: Measure(80, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				planText := "ChatGPT plan · Sign in in your browser"
				if lang == "ko" {
					planText = "ChatGPT 구독 · 브라우저로 바로 로그인"
				}
				blocks := []string{
					strings.Join([]string{
						RouteNoticeLine(f, RouteNotice{Provider: "Claude", Reason: "asked"}),
						RouteNoticeLine(f, RouteNotice{Provider: "ChatGPT", Reason: "limit"}),
						RouteNoticeLine(f, RouteNotice{Provider: "ChatGPT"}),
					}, "\n"),
					strings.Join(UsageRowsWithAccounts(f, []string{"openai"}, nil, windows, "openai", now), "\n"),
					strings.Join(UsageRowsWithAccounts(f, []string{"openai"}, map[string]string{"openai": "ex•••@example.com"}, windows, "openai", now), "\n"),
					strings.Join([]string{
						SignInAccountRow(f, planText, "", true),
						SignInAccountRow(f, planText, "ex•••@example.com", true),
						SignInAccountRow(f, "Claude", "ad•••@example.org", false),
					}, "\n"),
				}
				out := ansi.Strip(strings.Join(blocks, "\n\n"))
				checkPartsGolden(t, name, out)
			})
		}
	})

	renderRouteNotices := func(f Frame) string {
		lines := []string{
			RouteNoticeLine(f, RouteNotice{Provider: "anthropic", Reason: "asked"}),
			RouteNoticeLine(f, RouteNotice{Provider: "openai", Reason: "limit"}),
			RouteNoticeLine(f, RouteNotice{Provider: "openai"}),
		}
		return strings.Join(lines, "\n")
	}

	renderAccountLabels := func(f Frame) string {
		blocks := []string{
			strings.Join(UsageRowsWithAccounts(f, []string{"openai"}, map[string]string{"openai": "ex•••@example.com"}, windows, "openai", now), "\n"),
			strings.Join([]string{
				AccountChoiceRow(f, PlanAccount{Provider: "openai", Label: "ex•••@example.com", State: p.SignedIn}, "", true),
				AccountChoiceRow(f, PlanAccount{Provider: "anthropic", Label: "ad•••@example.org", State: p.Expired}, "", false),
				AccountChoiceRow(f, PlanAccount{Provider: "openai", Label: "stale@example.com", State: p.SignedOut}, "", false),
			}, "\n"),
		}
		return strings.Join(blocks, "\n\n")
	}

	t.Run("no-color-widths", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			for _, w := range []int{64, 80, 120} {
				f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				for _, tc := range []struct {
					prefix string
					out    string
				}{
					{"route-notice", ansi.Strip(renderRouteNotices(f))},
					{"account-label", ansi.Strip(renderAccountLabels(f))},
				} {
					name := fmt.Sprintf("%s-%s-%d", tc.prefix, lang, w)
					t.Run(name, func(t *testing.T) {
						for i, row := range strings.Split(tc.out, "\n") {
							if n := ansi.StringWidth(row); n > w {
								t.Errorf("row %d exceeds %d cells (%d): %q", i+1, w, n, row)
							}
							if strings.HasSuffix(row, " ") {
								t.Errorf("row %d has trailing space: %q", i+1, row)
							}
						}
						checkPartsGolden(t, name, tc.out)
					})
				}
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
			t.Setenv("BIV_THEME", tc.mode)
			f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
			for _, kind := range []struct {
				prefix string
				out    string
			}{
				{"route-notice", renderRouteNotices(f)},
				{"account-label", renderAccountLabels(f)},
			} {
				name := fmt.Sprintf("%s-styled-%s-%s-80", kind.prefix, tc.mode, tc.lang)
				t.Run(name, func(t *testing.T) {
					if !strings.Contains(kind.out, "\x1b[") {
						t.Fatal("styled output missing ANSI color sequences")
					}
					for i, row := range strings.Split(kind.out, "\n") {
						if n := ansi.StringWidth(ansi.Strip(row)); n > 80 {
							t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, ansi.Strip(row))
						}
					}
					checkPartsGolden(t, name, kind.out)
				})
			}
		}
	})
}
