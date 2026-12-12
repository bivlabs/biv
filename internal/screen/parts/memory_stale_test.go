package parts

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func sampleStaleMemoryRows(lang string, now time.Time) []MemoryRow {
	if lang == "ko" {
		return []MemoryRow{
			{
				Text:        "표를 만들 때 CSV 파일도 함께 저장해요",
				Origin:      "worked_out",
				Scope:       "workspace",
				Since:       now.AddDate(0, 0, -5),
				Always:      true,
				Stale:       true,
				StaleReason: MemoryStaleNewerNote,
				StaleNewer:  "표는 이제 XLSX 파일로만 저장해 줘",
			},
			{
				Text:        "서점 영업시간은 매일 오전 10시부터 오후 8시까지예요",
				Origin:      "seen",
				Scope:       "workspace",
				Since:       now.AddDate(0, 0, -7),
				Always:      false,
				Stale:       true,
				StaleReason: MemoryStaleFileChanged,
				StaleFile:   "docs/hours.md",
			},
			{
				Text:        "여름 한정 음료 메뉴는 별도 안내 페이지에 있어요",
				Origin:      "seen",
				Scope:       "workspace",
				Since:       now.AddDate(0, 0, -14),
				Always:      false,
				Stale:       true,
				StaleReason: MemoryStaleFileGone,
				StaleFile:   "docs/summer-menu.md",
			},
		}
	}
	return []MemoryRow{
		{
			Text:        "Save tables as CSV alongside the main file",
			Origin:      "worked_out",
			Scope:       "workspace",
			Since:       now.AddDate(0, 0, -5),
			Always:      true,
			Stale:       true,
			StaleReason: MemoryStaleNewerNote,
			StaleNewer:  "Save tables as XLSX only from now on",
		},
		{
			Text:        "The bookshop is open daily from 10:00 to 20:00",
			Origin:      "seen",
			Scope:       "workspace",
			Since:       now.AddDate(0, 0, -7),
			Always:      false,
			Stale:       true,
			StaleReason: MemoryStaleFileChanged,
			StaleFile:   "docs/hours.md",
		},
		{
			Text:        "Summer drink specials live on a separate menu page",
			Origin:      "seen",
			Scope:       "workspace",
			Since:       now.AddDate(0, 0, -14),
			Always:      false,
			Stale:       true,
			StaleReason: MemoryStaleFileGone,
			StaleFile:   "docs/summer-menu.md",
		},
	}
}

func TestMemoryListStaleBehavior(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			m := c.MemoryList

			for _, field := range []string{
				m.StaleNewerLabel, m.StaleNewerPlain,
				m.StaleFileChanged, m.StaleFileChangedPlain,
				m.StaleFileGone, m.StaleFileGonePlain,
				m.ActionKeep, m.KeptNotice,
			} {
				if field == "" {
					t.Fatalf("empty stale MemoryList label in %q", lang)
				}
				lower := strings.ToLower(field)
				for _, bad := range []string{"엔진", "engine", "에이전트", "agent", "주인님", "비브", "$", "₩", "€", "£", "¥"} {
					if strings.Contains(lower, bad) {
						t.Errorf("forbidden term %q in %q label %q", bad, lang, field)
					}
				}
			}

			if got := MemoryRowActionCount(MemoryRow{}); got != 2 {
				t.Errorf("active non-stale MemoryRowActionCount = %d, want 2", got)
			}
			if got := MemoryRowActionCount(MemoryRow{Stale: true}); got != 3 {
				t.Errorf("active stale MemoryRowActionCount = %d, want 3", got)
			}
			if got := MemoryRowActionCount(MemoryRow{Forgotten: true}); got != 1 {
				t.Errorf("forgotten MemoryRowActionCount = %d, want 1", got)
			}
			if got := MemoryRowActionCount(MemoryRow{Stale: true, Forgotten: true}); got != 1 {
				t.Errorf("forgotten stale MemoryRowActionCount = %d, want 1", got)
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			rows := sampleStaleMemoryRows(lang, now)

			closed := ansi.Strip(f.MemoryListFrame("bookshop", false, MemoryListState{Rows: rows, Selected: 0, Now: now}, ""))
			for _, want := range []string{
				m.MayBeOutdated,
				m.StaleNewerLabel, rows[0].StaleNewer,
				m.StaleFileChanged, rows[1].StaleFile,
				m.StaleFileGone, rows[2].StaleFile,
			} {
				if !strings.Contains(closed, want) {
					t.Errorf("closed stale frame missing %q:\n%s", want, closed)
				}
			}
			if strings.Contains(closed, m.ActionKeep) {
				t.Errorf("closed stale frame should not show %q:\n%s", m.ActionKeep, closed)
			}

			openKeep := ansi.Strip(f.MemoryListFrame("bookshop", false, MemoryListState{Rows: rows, Selected: 0, Action: 3, Now: now}, ""))
			for _, want := range []string{m.ActionChange, m.ActionForget, "▸ " + m.ActionKeep} {
				if !strings.Contains(openKeep, want) {
					t.Errorf("open stale action strip missing %q:\n%s", want, openKeep)
				}
			}

			nonStale := []MemoryRow{{
				Text:        rows[0].Text,
				Origin:      "said",
				Scope:       "workspace",
				Since:       now,
				Always:      true,
				Stale:       false,
				StaleReason: MemoryStaleNewerNote,
				StaleNewer:  rows[0].StaleNewer,
			}}
			openNonStale := ansi.Strip(f.MemoryListFrame("bookshop", false, MemoryListState{Rows: nonStale, Selected: 0, Action: 2, Now: now}, ""))
			if strings.Contains(openNonStale, m.ActionKeep) || strings.Contains(openNonStale, m.StaleNewerLabel) {
				t.Errorf("non-stale row leaked Keep or stale reason:\n%s", openNonStale)
			}

			for _, tc := range []struct {
				reason string
				want   string
			}{
				{MemoryStaleNewerNote, m.StaleNewerPlain},
				{MemoryStaleFileChanged, m.StaleFileChangedPlain},
				{MemoryStaleFileGone, m.StaleFileGonePlain},
			} {
				got := ansi.Strip(f.MemoryListFrame("bookshop", false, MemoryListState{
					Rows: []MemoryRow{{Text: "Note", Origin: "seen", Scope: "workspace", Since: now, Stale: true, StaleReason: tc.reason}},
					Now:  now,
				}, ""))
				if !strings.Contains(got, tc.want) {
					t.Errorf("stale fallback for %q missing %q:\n%s", tc.reason, tc.want, got)
				}
			}

			narrow := Frame{Layout: Measure(64, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			longFile := "apps/storefront/src/components/hours/opening-hours.tsx"
			narrowOut := ansi.Strip(narrow.MemoryListFrame("bookshop", false, MemoryListState{
				Rows: []MemoryRow{{Text: "Hours note", Origin: "seen", Scope: "workspace", Since: now, Stale: true, StaleReason: MemoryStaleFileChanged, StaleFile: longFile}},
				Now:  now,
			}, ""))
			if !strings.Contains(narrowOut, "opening-hours.tsx") {
				t.Errorf("64-col stale path dropped filename tail:\n%s", narrowOut)
			}
			for i, line := range strings.Split(narrowOut, "\n") {
				if n := ansi.StringWidth(line); n > 64 {
					t.Errorf("64-col line %d exceeds 64 cells (%d): %q", i+1, n, line)
				}
			}

			kept := ansi.Strip(f.MemoryListFrame("bookshop", false, MemoryListState{
				Rows:   []MemoryRow{{Text: rows[0].Text, Origin: rows[0].Origin, Scope: rows[0].Scope, Since: rows[0].Since, Always: true}},
				Notice: m.KeptNotice,
				Now:    now,
			}, ""))
			if !strings.Contains(kept, m.KeptNotice) {
				t.Errorf("kept frame missing KeptNotice %q:\n%s", m.KeptNotice, kept)
			}
		})
	}
}

func TestMemoryListStaleGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		type scene struct {
			name  string
			state func(lang string) MemoryListState
			sizes [][2]int
		}
		scenes := []scene{
			{
				name: "stale",
				state: func(lang string) MemoryListState {
					return MemoryListState{Rows: sampleStaleMemoryRows(lang, now), Selected: 0, Now: now}
				},
				sizes: [][2]int{{64, 24}, {80, 24}},
			},
			{
				name: "stale-actions-newer",
				state: func(lang string) MemoryListState {
					return MemoryListState{Rows: sampleStaleMemoryRows(lang, now), Selected: 0, Action: 3, Now: now}
				},
				sizes: [][2]int{{80, 24}},
			},
			{
				name: "stale-actions-changed",
				state: func(lang string) MemoryListState {
					return MemoryListState{Rows: sampleStaleMemoryRows(lang, now), Selected: 1, Action: 3, Now: now}
				},
				sizes: [][2]int{{80, 24}},
			},
			{
				name: "stale-actions-gone",
				state: func(lang string) MemoryListState {
					return MemoryListState{Rows: sampleStaleMemoryRows(lang, now), Selected: 2, Action: 3, Now: now}
				},
				sizes: [][2]int{{80, 24}},
			},
			{
				name: "stale-kept",
				state: func(lang string) MemoryListState {
					rows := sampleStaleMemoryRows(lang, now)
					rows[0].Stale, rows[0].StaleReason, rows[0].StaleNewer = false, "", ""
					return MemoryListState{Rows: rows, Selected: 0, Notice: Words(lang).MemoryList.KeptNotice, Now: now}
				},
				sizes: [][2]int{{80, 24}},
			},
		}

		for _, lang := range []string{"ko", "en"} {
			for _, sc := range scenes {
				for _, sz := range sc.sizes {
					w, h := sz[0], sz[1]
					name := fmt.Sprintf("memory-list-%s-%s-%dx%d", sc.name, lang, w, h)
					t.Run(name, func(t *testing.T) {
						f := Frame{Layout: Measure(w, h), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
						frame := ansi.Strip(f.MemoryListFrame("bookshop", false, sc.state(lang), ""))
						rows := strings.Split(frame, "\n")
						if len(rows) != h {
							t.Fatalf("got %d rows, want %d", len(rows), h)
						}
						for i, row := range rows {
							if n := ansi.StringWidth(row); n > w {
								t.Errorf("row %d exceeds %d cells (%d): %q", i+1, w, n, row)
							}
							if strings.HasSuffix(row, " ") {
								t.Errorf("row %d has trailing space in NO_COLOR: %q", i+1, row)
							}
						}
						checkPartsGolden(t, name, frame)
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
			name := fmt.Sprintf("memory-list-stale-styled-%s-%s-80x24", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				frame := f.MemoryListFrame("bookshop", false, MemoryListState{
					Rows:     sampleStaleMemoryRows(tc.lang, now),
					Selected: 0,
					Action:   3,
					Now:      now,
				}, "")
				if !strings.Contains(frame, "\x1b[") {
					t.Fatal("styled frame missing ANSI color sequences")
				}
				rows := strings.Split(frame, "\n")
				if len(rows) != 24 {
					t.Fatalf("got %d rows, want 24", len(rows))
				}
				for i, row := range rows {
					if n := ansi.StringWidth(row); n > 80 {
						t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, ansi.Strip(row))
					}
				}
				checkPartsGolden(t, name, frame)
			})
		}
	})
}
