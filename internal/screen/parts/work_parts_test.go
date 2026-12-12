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

func samplePartRows(lang string, now time.Time) []PartRow {
	if lang == "ko" {
		return []PartRow{
			{Line: "로그인 화면의 입력 흐름을 확인하는 중", State: "running", Started: now.Add(-14 * time.Second)},
			{Line: "메뉴판 가격표를 항목별로 정리했어요", State: "done", Started: now.Add(-40 * time.Second)},
			{Line: "모바일 화면 캡처를 불러오지 못했어요", State: "failed", Started: now.Add(-28 * time.Second)},
			{Line: "이전 공지 파일 정리를 중단했어요", State: "stopped", Started: now.Add(-22 * time.Second)},
			{Line: "오시는 길 지도 링크가 열리는지 확인하는 중", State: "running", Started: now.Add(-7 * time.Second)},
			{Line: "사진 폴더 이름 규칙을 맞췄어요", State: "done", Started: now.Add(-50 * time.Second)},
		}
	}
	return []PartRow{
		{Line: "Checking the sign-in flow in the browser", State: "running", Started: now.Add(-14 * time.Second)},
		{Line: "Organized the menu price table by category", State: "done", Started: now.Add(-40 * time.Second)},
		{Line: "Could not capture the mobile screen", State: "failed", Started: now.Add(-28 * time.Second)},
		{Line: "Stopped sorting the older notice files", State: "stopped", Started: now.Add(-22 * time.Second)},
		{Line: "Checking whether the map directions link opens", State: "running", Started: now.Add(-7 * time.Second)},
		{Line: "Renamed the photo folders by date", State: "done", Started: now.Add(-50 * time.Second)},
	}
}

func TestWorkPartsCopyDerived(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 6, 20, 45, 0, 0, time.UTC)

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			wp := c.WorkParts

			for _, field := range []string{
				wp.Heading[0], wp.Heading[1], wp.AllDone[0], wp.AllDone[1],
				wp.EndedHeading, wp.CountDone[0], wp.CountFailed[0], wp.CountStopped[0],
				wp.StateRunning, wp.StateDone, wp.StateFailed, wp.StateStopped, wp.StateFallback,
				wp.More[0], wp.MoreAbove[0], wp.Untitled, wp.TinyRunning[0], wp.TinyAllDone[0], wp.TinyEnded,
			} {
				if field == "" {
					t.Fatalf("empty WorkParts label in %q", lang)
				}
				lower := strings.ToLower(field)
				for _, bad := range []string{"엔진", "에이전트", "주인님", "비브", "도우미", "agent", "subagent", "?"} {
					if strings.Contains(lower, bad) {
						t.Errorf("forbidden term %q in %q label %q", bad, lang, field)
					}
				}
			}

			states := []string{wp.StateRunning, wp.StateDone, wp.StateFailed, wp.StateStopped}
			for i := range states {
				for j := i + 1; j < len(states); j++ {
					if states[i] == states[j] {
						t.Errorf("duplicate state text mark %q in %q", states[i], lang)
					}
				}
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			all := samplePartRows(lang, now)

			if got := PartRows(f, PartRowsState{Selected: -1, Now: now}); len(got) != 0 {
				t.Errorf("empty PartRows = %q, want nil", got)
			}

			mixed := ansi.Strip(strings.Join(PartRows(f, PartRowsState{Rows: all[:3], Selected: -1, Now: now}), "\n"))
			for _, want := range []string{formatCount(wp.Heading, 3), wp.StateRunning, wp.StateDone, wp.StateFailed} {
				if !strings.Contains(mixed, want) {
					t.Errorf("mixed PartRows missing %q:\n%s", want, mixed)
				}
			}

			six := PartRows(f, PartRowsState{Rows: all, Selected: -1, Now: now})
			if len(six) != 6 {
				t.Fatalf("six parts got %d lines, want 6:\n%s", len(six), strings.Join(six, "\n"))
			}
			if got := ansi.Strip(six[len(six)-1]); !strings.Contains(got, formatCount(wp.More, 2)) {
				t.Errorf("six parts missing count line %q: %q", formatCount(wp.More, 2), got)
			}

			doneOnly := []PartRow{{Line: all[1].Line, State: "done"}, {Line: all[5].Line, State: "done"}}
			folded := PartRows(f, PartRowsState{Rows: doneOnly, Selected: -1, Now: now})
			if len(folded) != 1 || !strings.Contains(ansi.Strip(folded[0]), formatCount(wp.AllDone, 2)) {
				t.Errorf("all-done PartRows = %q, want single summary line", folded)
			}

			doneFailed := []PartRow{all[1], all[5], all[2]}
			dfOut := ansi.Strip(strings.Join(PartRows(f, PartRowsState{Rows: doneFailed, Selected: -1, Now: now}), "\n"))
			if !strings.Contains(dfOut, wp.EndedSummary(2, 1, 0)) || strings.Contains(dfOut, formatCount(wp.Heading, 3)) {
				t.Errorf("done+failed heading mismatch:\n%s", dfOut)
			}
			doneStopped := []PartRow{all[1], all[5], all[3]}
			dsOut := ansi.Strip(strings.Join(PartRows(f, PartRowsState{Rows: doneStopped, Selected: -1, Now: now}), "\n"))
			if !strings.Contains(dsOut, wp.EndedSummary(2, 0, 1)) || strings.Contains(dsOut, formatCount(wp.Heading, 3)) {
				t.Errorf("done+stopped heading mismatch:\n%s", dsOut)
			}

			focused := ansi.Strip(strings.Join(PartRows(f, PartRowsState{Rows: all[:3], Selected: 1, Now: now}), "\n"))
			if !strings.Contains(focused, c.Evidence.Details) {
				t.Errorf("focused row missing %q:\n%s", c.Evidence.Details, focused)
			}

			tiny := f
			tiny.Layout = Measure(48, 12)
			for _, st := range []PartRowsState{
				{Rows: all[:2], Selected: -1, Now: now},
				{Rows: all[:2], Selected: 0, Now: now},
				{Rows: doneOnly, Selected: -1, Now: now},
			} {
				rows := PartRows(tiny, st)
				if len(rows) != 1 || ansi.StringWidth(rows[0]) > 48 {
					t.Errorf("tiny PartRows(%+v) = %q", st, rows)
				}
			}
		})
	}
}

func TestWorkPartsGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 6, 20, 45, 0, 0, time.UTC)

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			all := samplePartRows(lang, now)
			twoRunning := []PartRow{all[0], all[4]}
			mixed := all[:3]
			doneFailed := []PartRow{all[1], all[5], all[2]}
			doneStopped := []PartRow{all[1], all[5], all[3]}
			doneOnly := []PartRow{{Line: all[1].Line, State: "done"}, {Line: all[5].Line, State: "done"}, {Line: all[1].Line, State: "done"}}

			for _, w := range []int{64, 80, 120} {
				name := fmt.Sprintf("parts-work-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					blocks := []string{
						strings.Join(PartRows(f, PartRowsState{Rows: twoRunning, Selected: -1, Now: now}), "\n"),
						strings.Join(PartRows(f, PartRowsState{Rows: mixed, Selected: -1, Now: now}), "\n"),
						strings.Join(PartRows(f, PartRowsState{Rows: mixed, Selected: 1, Now: now}), "\n"),
						strings.Join(PartRows(f, PartRowsState{Rows: doneFailed, Selected: -1, Now: now}), "\n"),
						strings.Join(PartRows(f, PartRowsState{Rows: doneStopped, Selected: -1, Now: now}), "\n"),
						strings.Join(PartRows(f, PartRowsState{Rows: all, Selected: -1, Now: now}), "\n"),
						strings.Join(PartRows(f, PartRowsState{Rows: doneOnly, Selected: -1, Now: now}), "\n"),
					}
					out := ansi.Strip(strings.Join(blocks, "\n\n"))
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

			t.Run("parts-work-tiny-"+lang, func(t *testing.T) {
				f := Frame{Layout: Measure(48, 12), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				lines := []string{
					PartRows(f, PartRowsState{Rows: twoRunning, Selected: -1, Now: now})[0],
					PartRows(f, PartRowsState{Rows: mixed, Selected: 1, Now: now})[0],
					PartRows(f, PartRowsState{Rows: doneFailed, Selected: -1, Now: now})[0],
					PartRows(f, PartRowsState{Rows: doneStopped, Selected: -1, Now: now})[0],
					PartRows(f, PartRowsState{Rows: doneOnly, Selected: -1, Now: now})[0],
				}
				out := ansi.Strip(strings.Join(lines, "\n"))
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > 48 {
						t.Errorf("tiny row %d exceeds 48 cells (%d): %q", i+1, n, row)
					}
					if strings.HasSuffix(row, " ") {
						t.Errorf("tiny row %d has trailing space: %q", i+1, row)
					}
				}
				checkPartsGolden(t, "parts-work-tiny-"+lang+"-48x12", out)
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
			name := fmt.Sprintf("parts-work-styled-%s-%s-80", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				all := samplePartRows(tc.lang, now)
				doneFailed := []PartRow{all[1], all[5], all[2]}
				doneStopped := []PartRow{all[1], all[5], all[3]}
				doneOnly := []PartRow{{Line: all[1].Line, State: "done"}, {Line: all[5].Line, State: "done"}}
				blocks := []string{
					strings.Join(PartRows(f, PartRowsState{Rows: all[:3], Selected: 1, Now: now}), "\n"),
					strings.Join(PartRows(f, PartRowsState{Rows: doneFailed, Selected: -1, Now: now}), "\n"),
					strings.Join(PartRows(f, PartRowsState{Rows: doneStopped, Selected: -1, Now: now}), "\n"),
					strings.Join(PartRows(f, PartRowsState{Rows: all, Selected: -1, Now: now}), "\n"),
					strings.Join(PartRows(f, PartRowsState{Rows: doneOnly, Selected: -1, Now: now}), "\n"),
				}
				out := strings.Join(blocks, "\n\n")
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled output missing ANSI color sequences")
				}
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > 80 {
						t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, ansi.Strip(row))
					}
				}
				checkPartsGolden(t, name, out)
			})
		}
	})
}
