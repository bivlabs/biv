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

func TestFooterMultiPlanCompactsBeforeDropping(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	reset := now.Add(6 * time.Hour)
	turnLong := &p.Turn{StartedAt: now.Add(-(2*time.Minute + 15*time.Second))}

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			base := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}

			checkLine := func(label, row string, wantWidth int, wants ...string) {
				t.Helper()
				plain := ansi.Strip(row)
				if n := ansi.StringWidth(plain); n != wantWidth {
					t.Errorf("%s width = %d, want %d: %q", label, n, wantWidth, plain)
				}
				for _, w := range wants {
					if !strings.Contains(plain, w) {
						t.Errorf("%s missing %q: %q", label, w, plain)
					}
				}
			}

			bothChecking := base
			bothChecking.Readings = []Reading{
				{Provider: "openai", Subscribed: true, Checking: true},
				{Provider: "anthropic", Subscribed: true, Checking: true},
			}
			checkLine("idle-both-checking", bothChecking.Footer("bookshop", false, nil, now), 80, "ChatGPT", "Claude", c.Footer.Checking)
			checkLine("working-both-checking", bothChecking.Footer("bookshop", false, turnLong, now), 80, "ChatGPT", "Claude", c.Footer.Checking)

			bothUnknown := base
			bothUnknown.Readings = []Reading{
				{Provider: "openai", Subscribed: true},
				{Provider: "anthropic", Subscribed: true},
			}
			checkLine("idle-both-unknown", bothUnknown.Footer("bookshop", false, nil, now), 80, "ChatGPT "+c.Footer.UnknownShort, "Claude "+c.Footer.UnknownShort)
			checkLine("working-both-unknown", bothUnknown.Footer("bookshop", false, turnLong, now), 80, "ChatGPT "+c.Footer.UnknownShort, "Claude "+c.Footer.UnknownShort)
			checkLine("gate-short-keys-both-unknown", bothUnknown.GateFooter("○ "+c.Ready, c.Usage.Close, now), 80, "ChatGPT "+c.Footer.Unknown, "Claude "+c.Footer.Unknown)
			checkLine("gate-tight-both-unknown", bothUnknown.GateFooter("? "+c.Working, c.PickSkip, now), 80, "ChatGPT "+c.Footer.UnknownShort, "Claude "+c.Footer.UnknownShort)

			mixed := base
			mixed.Readings = []Reading{
				{Provider: "openai", Subscribed: true, Windows: []p.QuotaWindow{{Provider: "openai", Window: "five_hour", UsedPercent: 18}}},
				{Provider: "anthropic", Subscribed: true},
			}
			checkLine("idle-mixed", mixed.Footer("bookshop", false, nil, now), 80,
				"ChatGPT "+fmt.Sprintf(c.Footer.Remaining, 82), "Claude")
			checkLine("working-mixed", mixed.Footer("bookshop", false, turnLong, now), 80,
				"ChatGPT", "82%", "Claude "+c.Footer.UnknownShort)

			bothPct := base
			bothPct.Readings = []Reading{
				{Provider: "openai", Subscribed: true, Windows: []p.QuotaWindow{{Provider: "openai", Window: "five_hour", UsedPercent: 7}}},
				{Provider: "anthropic", Subscribed: true, Windows: []p.QuotaWindow{{Provider: "anthropic", Window: "five_hour", UsedPercent: 19}}},
			}
			checkLine("working-both-pct", bothPct.Footer("bookshop", false, turnLong, now), 80, "ChatGPT 93%", "Claude 81%")

			staleAndLow := base
			staleAndLow.Readings = []Reading{
				{Provider: "openai", Subscribed: true, Age: 12 * time.Minute, Windows: []p.QuotaWindow{{Provider: "openai", Window: "five_hour", UsedPercent: 25, ResetsAt: &reset}}},
				{Provider: "anthropic", Subscribed: true, Windows: []p.QuotaWindow{{Provider: "anthropic", Window: "five_hour", UsedPercent: 80, ResetsAt: &reset}}},
			}
			checkLine("gate-stale-and-low", staleAndLow.GateFooter("○ "+c.Ready, c.Usage.Close, now), 80,
				"ChatGPT 75%", fmt.Sprintf(c.Footer.Ago, 12), "! Claude 20%")

			singleUnknown := base
			singleUnknown.Readings = []Reading{{Provider: "openai", Subscribed: true}}
			checkLine("single-unknown", singleUnknown.Footer("bookshop", false, nil, now), 80, "ChatGPT "+c.Footer.Unknown)

			cramped := Frame{
				Layout: Measure(60, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true),
				Readings: []Reading{
					{Provider: "openai", Subscribed: true, Age: 12 * time.Minute, Windows: []p.QuotaWindow{{Provider: "openai", Window: "five_hour", UsedPercent: 38}}},
					{Provider: "anthropic", Subscribed: true, Age: 12 * time.Minute, Windows: []p.QuotaWindow{{Provider: "anthropic", Window: "five_hour", UsedPercent: 53}}},
				},
			}
			plain := ansi.Strip(cramped.Footer("bookshop", false, nil, now))
			if ansi.StringWidth(plain) != 60 || !strings.Contains(plain, "62%") || strings.Contains(plain, "Claude") {
				t.Errorf("cramped 60-col stale footer expected first plan only: %q", plain)
			}
		})
	}
}

func TestFooterMultiPlanGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	reset := now.Add(6 * time.Hour)
	turnLong := &p.Turn{StartedAt: now.Add(-(2*time.Minute + 15*time.Second))}

	for _, lang := range []string{"ko", "en"} {
		name := fmt.Sprintf("footer-multiplan-%s-80", lang)
		t.Run(name, func(t *testing.T) {
			c := Words(lang)
			base := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}

			bothChecking := base
			bothChecking.Readings = []Reading{
				{Provider: "openai", Subscribed: true, Checking: true},
				{Provider: "anthropic", Subscribed: true, Checking: true},
			}
			bothUnknown := base
			bothUnknown.Readings = []Reading{
				{Provider: "openai", Subscribed: true},
				{Provider: "anthropic", Subscribed: true},
			}
			mixed := base
			mixed.Readings = []Reading{
				{Provider: "openai", Subscribed: true, Windows: []p.QuotaWindow{{Provider: "openai", Window: "five_hour", UsedPercent: 18}}},
				{Provider: "anthropic", Subscribed: true},
			}
			bothPct := base
			bothPct.Readings = []Reading{
				{Provider: "openai", Subscribed: true, Windows: []p.QuotaWindow{{Provider: "openai", Window: "five_hour", UsedPercent: 7}}},
				{Provider: "anthropic", Subscribed: true, Windows: []p.QuotaWindow{{Provider: "anthropic", Window: "five_hour", UsedPercent: 19}}},
			}
			bothLow := base
			bothLow.Readings = []Reading{
				{Provider: "openai", Subscribed: true, Windows: []p.QuotaWindow{{Provider: "openai", Window: "five_hour", UsedPercent: 88, ResetsAt: &reset}}},
				{Provider: "anthropic", Subscribed: true, Windows: []p.QuotaWindow{{Provider: "anthropic", Window: "five_hour", UsedPercent: 100, ResetsAt: &reset}}},
			}

			rows := []string{
				bothChecking.Footer("bookshop", false, nil, now),
				bothChecking.Footer("bookshop", false, turnLong, now),
				bothUnknown.Footer("bookshop", false, nil, now),
				mixed.Footer("bookshop", false, nil, now),
				bothPct.Footer("bookshop", false, turnLong, now),
				bothLow.Footer("bookshop", false, nil, now),
				bothUnknown.GateFooter("○ "+c.Ready, c.Usage.Close, now),
			}
			var plain []string
			for i, r := range rows {
				p := ansi.Strip(r)
				if n := ansi.StringWidth(p); n != 80 {
					t.Errorf("row %d width = %d, want 80: %q", i+1, n, p)
				}
				plain = append(plain, p)
			}
			checkPartsGolden(t, name, strings.Join(plain, "\n"))
		})
	}
}
