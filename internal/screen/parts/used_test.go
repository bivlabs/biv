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

func sampleUsedMeasured() UsedState {
	return UsedState{
		Conversation: UsedSpan{
			Turns: 2, Measured: 2,
			Plan: []p.PlanShare{
				{Provider: "openai", Window: "five_hour", EstimatedUsedPercent: 3.6, Turns: 2},
				{Provider: "openai", Window: "seven_day", EstimatedUsedPercent: 0.7, Turns: 2},
			},
		},
		ThisWeek: UsedSpan{
			Turns: 6, Measured: 6,
			Plan: []p.PlanShare{
				{Provider: "openai", Window: "five_hour", EstimatedUsedPercent: 16.2, Turns: 6},
				{Provider: "openai", Window: "seven_day", EstimatedUsedPercent: 32.4, Turns: 6},
			},
		},
		LastWeek: UsedSpan{
			Turns: 4, Measured: 4,
			Plan: []p.PlanShare{
				{Provider: "openai", Window: "seven_day", EstimatedUsedPercent: 24.1, Turns: 4},
			},
		},
		Elsewhere: true,
	}
}

func sampleUsedNotMeasured() UsedState {
	return UsedState{
		Conversation: UsedSpan{Turns: 2, Measured: 0},
		ThisWeek:     UsedSpan{Turns: 5, Measured: 0},
		LastWeek:     UsedSpan{Turns: 0, Measured: 0},
	}
}

func sampleUsedPartial() UsedState {
	return UsedState{
		Conversation: UsedSpan{Turns: 2, Measured: 0},
		ThisWeek: UsedSpan{
			Turns: 5, Measured: 3,
			Plan: []p.PlanShare{
				{Provider: "openai", Window: "five_hour", EstimatedUsedPercent: 9.4, Turns: 2},
				{Provider: "openai", Window: "seven_day", EstimatedUsedPercent: 14.2, Turns: 2},
				{Provider: "anthropic", Window: "five_hour", EstimatedUsedPercent: 4.1, Turns: 1},
			},
		},
		LastWeek: UsedSpan{Turns: 0, Measured: 0},
	}
}

func renderLimitsWithUsed(f Frame, s UsedState, now time.Time) string {
	f.Full = true
	reset5h := now.Add(3 * time.Hour)
	resetWk := now.Add(48 * time.Hour)
	windows := []p.QuotaWindow{
		{Provider: "openai", Window: "five_hour", UsedPercent: 25, ResetsAt: &reset5h},
		{Provider: "openai", Window: "seven_day", UsedPercent: 32, ResetsAt: &resetWk},
	}
	body := f.UsageRows([]string{"openai"}, windows, "openai", now)
	body = append(body, "")
	body = append(body, UsedRows(f, s)...)

	header := f.Header("bookshop", "", false)
	if !hasSurface(f.Theme.Bar) {
		connected := "Connected"
		if f.Copy.Usage.Korean {
			connected = "연결됨"
		}
		header = f.Header("bookshop", connected, false)
	}
	closeHint := f.EscHint(f.Copy.Usage.Close)
	keys := closeHint
	room := max(1, f.Height-len(header)-6)
	if len(body) > room {
		keys += " · " + f.Copy.Detail.Scroll
	}
	card, _ := f.Card(f.Copy.Usage.Title, "/limits", keys, body, 0, room+4, f.Theme.Accent)
	footer := f.GateFooter("○ "+f.Copy.Ready, closeHint, now)
	return f.Join(header, append([]string{""}, card...), nil, []string{footer}, true)
}

func TestUsedCopyDerived(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			u := c.Used

			for _, field := range []string{
				u.Heading, u.EstimateNote, u.Empty, u.TinyEmpty,
				u.NotMeasured, u.TinyNotMeasured,
				u.Conversation, u.ThisWeek, u.LastWeek,
				u.SpanNone, u.SpanNotMeasured, u.NoWeekly, u.Partial, u.TinyPartial,
				u.AboutPercent, u.UnderOne, u.Elsewhere,
			} {
				if field == "" {
					t.Fatalf("empty Used label in %q", lang)
				}
				lower := strings.ToLower(field)
				for _, bad := range []string{"엔진", "주인님", "비브", "$", "₩", "€", "£", "¥", "usd", "요금", "가격", "token", "토큰", "?"} {
					if strings.Contains(lower, bad) {
						t.Errorf("forbidden term %q in %q label %q", bad, lang, field)
					}
				}
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}

			empty := ansi.Strip(strings.Join(UsedRows(f, UsedState{}), "\n"))
			emptyFlat := strings.Join(strings.Fields(empty), " ")
			if !strings.Contains(emptyFlat, u.Heading) || !strings.Contains(emptyFlat, u.Empty) {
				t.Errorf("empty UsedRows missing copy:\n%s", empty)
			}
			if strings.Contains(empty, "0%") || strings.Contains(emptyFlat, u.NotMeasured) {
				t.Errorf("empty UsedRows leaked 0%% or NotMeasured:\n%s", empty)
			}

			nm := ansi.Strip(strings.Join(UsedRows(f, sampleUsedNotMeasured()), "\n"))
			nmFlat := strings.Join(strings.Fields(nm), " ")
			if !strings.Contains(nmFlat, u.EstimateNote) || !strings.Contains(nmFlat, u.NotMeasured) {
				t.Errorf("not-measured UsedRows missing copy:\n%s", nm)
			}
			if strings.Contains(nmFlat, u.Empty) || strings.Contains(nm, "0%") {
				t.Errorf("not-measured UsedRows leaked Empty or 0%%:\n%s", nm)
			}

			ms := sampleUsedMeasured()
			measured := ansi.Strip(strings.Join(UsedRows(f, ms), "\n"))
			for _, want := range []string{
				u.Heading, u.EstimateNote, u.Conversation, u.ThisWeek, u.LastWeek,
				c.Usage.FiveHour, c.Usage.Weekly,
				fmt.Sprintf(u.AboutPercent, 4), u.UnderOne,
				fmt.Sprintf(u.AboutPercent, 32), fmt.Sprintf(u.AboutPercent, 24),
				u.Elsewhere,
			} {
				if !strings.Contains(measured, want) {
					t.Errorf("measured UsedRows missing %q:\n%s", want, measured)
				}
			}
			if strings.Contains(measured, fmt.Sprintf(u.AboutPercent, 16)) {
				t.Errorf("This week should omit five_hour sum (%s):\n%s", fmt.Sprintf(u.AboutPercent, 16), measured)
			}
			for _, banned := range []string{"$", "₩", "€", "£", "¥", "token", "토큰"} {
				if strings.Contains(strings.ToLower(measured), banned) {
					t.Errorf("measured UsedRows leaked %q:\n%s", banned, measured)
				}
			}

			ps := sampleUsedPartial()
			partial := ansi.Strip(strings.Join(UsedRows(f, ps), "\n"))
			wantPartial := usedPartialNote(f, ps.ThisWeek)
			for _, want := range []string{wantPartial, u.SpanNotMeasured, u.SpanNone, u.NoWeekly, "ChatGPT", "Claude"} {
				if !strings.Contains(partial, want) {
					t.Errorf("partial UsedRows missing %q:\n%s", want, partial)
				}
			}
			if strings.Contains(partial, fmt.Sprintf(u.AboutPercent, 9)) || strings.Contains(partial, fmt.Sprintf(u.AboutPercent, 4)) {
				t.Errorf("partial week span leaked five_hour sum:\n%s", partial)
			}
			if strings.Contains(partial, u.Elsewhere) {
				t.Errorf("partial UsedRows showed Elsewhere when false:\n%s", partial)
			}

			over := UsedState{
				ThisWeek: UsedSpan{
					Turns: 12, Measured: 12,
					Plan: []p.PlanShare{{Provider: "openai", Window: "seven_day", EstimatedUsedPercent: 112.4, Turns: 12}},
				},
			}
			overText := ansi.Strip(strings.Join(UsedRows(f, over), "\n"))
			if !strings.Contains(overText, fmt.Sprintf(u.AboutPercent, 112)) {
				t.Errorf("over-100%% sum clamped text falsely:\n%s", overText)
			}

			narrow := f
			narrow.Layout = Measure(64, 24)
			for _, st := range []UsedState{ms, ps} {
				for _, r := range UsedRows(narrow, st) {
					if n := ansi.StringWidth(ansi.Strip(r)); n > narrow.Block-4 {
						t.Errorf("64-col UsedRows overflow (%d > %d): %q", n, narrow.Block-4, ansi.Strip(r))
					}
				}
			}

			tiny := f
			tiny.Layout = Measure(52, 12)
			for _, st := range []UsedState{{}, sampleUsedNotMeasured(), ms, ps} {
				rows := UsedRows(tiny, st)
				if len(rows) == 0 || len(rows) > 2 {
					t.Fatalf("tiny UsedRows got %d rows, want 1-2", len(rows))
				}
				for _, r := range rows {
					if ansi.StringWidth(r) > 52 {
						t.Errorf("tiny UsedRows overflow: %q", r)
					}
				}
			}
		})
	}
}

func TestUsedGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		type scene struct {
			name  string
			state UsedState
			sizes [][2]int
		}
		scenes := []scene{
			{"measured", sampleUsedMeasured(), [][2]int{{64, 24}, {80, 24}, {120, 36}}},
			{"partial", sampleUsedPartial(), [][2]int{{80, 24}}},
			{"not-measured", sampleUsedNotMeasured(), [][2]int{{80, 24}}},
			{"empty", UsedState{}, [][2]int{{80, 24}}},
		}
		for _, lang := range []string{"ko", "en"} {
			for _, sc := range scenes {
				for _, sz := range sc.sizes {
					w, h := sz[0], sz[1]
					name := fmt.Sprintf("used-%s-%s-%dx%d", sc.name, lang, w, h)
					t.Run(name, func(t *testing.T) {
						f := Frame{Layout: Measure(w, h), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
						out := ansi.Strip(renderLimitsWithUsed(f, sc.state, now))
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
			}
		}

		for _, lang := range []string{"ko", "en"} {
			name := fmt.Sprintf("used-section-%s-80", lang)
			t.Run(name, func(t *testing.T) {
				f := Frame{Layout: Measure(80, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				out := ansi.Strip(strings.Join(UsedRows(f, sampleUsedMeasured()), "\n"))
				checkPartsGolden(t, name, out)
			})
		}

		for _, lang := range []string{"ko", "en"} {
			name := fmt.Sprintf("used-tiny-%s-52x12", lang)
			t.Run(name, func(t *testing.T) {
				f := Frame{Layout: Measure(52, 12), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				lines := append([]string{}, UsedRows(f, sampleUsedMeasured())...)
				lines = append(lines, "")
				lines = append(lines, UsedRows(f, sampleUsedPartial())...)
				lines = append(lines, "")
				lines = append(lines, UsedRows(f, sampleUsedNotMeasured())...)
				lines = append(lines, "")
				lines = append(lines, UsedRows(f, UsedState{})...)
				out := ansi.Strip(strings.Join(lines, "\n"))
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
			name := fmt.Sprintf("used-styled-%s-%s-120x36", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(120, 36), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				out := renderLimitsWithUsed(f, sampleUsedMeasured(), now)
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled limits+used frame missing ANSI color sequences")
				}
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > 120 {
						t.Errorf("row %d exceeds 120 cells (%d): %q", i+1, n, ansi.Strip(row))
					}
				}
				checkPartsGolden(t, name, out)
			})
		}
	})
}
