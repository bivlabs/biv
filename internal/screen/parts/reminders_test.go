package parts

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func sampleReminderItems(lang string, now time.Time) []ReminderNoteItem {
	due := func(h, m int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	}
	if lang == "ko" {
		return []ReminderNoteItem{
			{Text: "서버 상태 확인하기", Due: due(6, 0), Outcome: ReminderRan},
			{Text: "매일 아침 매출 요약 정리", Due: due(7, 0), Outcome: ReminderLate, Missed: 3},
			{Text: "주간 리포트 초안 보내기", Due: due(8, 30), Outcome: ReminderNotRun, Reason: ReminderReasonSignIn},
			{Text: "거래처에 견적서 메일 발송하기", Due: due(9, 0), Outcome: ReminderHeld},
		}
	}
	return []ReminderNoteItem{
		{Text: "Check server health", Due: due(6, 0), Outcome: ReminderRan},
		{Text: "Summarize daily morning sales", Due: due(7, 0), Outcome: ReminderLate, Missed: 3},
		{Text: "Send the weekly report draft", Due: due(8, 30), Outcome: ReminderNotRun, Reason: ReminderReasonSignIn},
		{Text: "Send the quote email to the vendor", Due: due(9, 0), Outcome: ReminderHeld},
	}
}

func sampleReminderMany(lang string, now time.Time) []ReminderNoteItem {
	due := func(dayOffset, h, m int) time.Time {
		base := now.AddDate(0, 0, dayOffset)
		return time.Date(base.Year(), base.Month(), base.Day(), h, m, 0, 0, now.Location())
	}
	if lang == "ko" {
		return []ReminderNoteItem{
			{Text: "새벽 백업 로그 확인", Due: due(0, 5, 30), Outcome: ReminderRan},
			{Text: "고객 문의 목록 분류", Due: due(0, 6, 45), Outcome: ReminderRan},
			{Text: "지난달 미정산 항목 점검 및 알림 메일 발송 준비", Due: due(-1, 18, 0), Outcome: ReminderLate, Missed: 2},
			{Text: "자동화 스크립트로 공지 초안 올리기", Due: due(0, 8, 0), Outcome: ReminderNotRun, Reason: ReminderReasonNotAllowed},
			{Text: "구독 사용량 확인하기", Due: due(0, 8, 30), Outcome: ReminderNotRun, Reason: ReminderReasonError},
			{Text: "거래처에 최종 견적서 보내기", Due: due(0, 9, 0), Outcome: ReminderHeld},
		}
	}
	return []ReminderNoteItem{
		{Text: "Check overnight backup log", Due: due(0, 5, 30), Outcome: ReminderRan},
		{Text: "Sort new customer messages", Due: due(0, 6, 45), Outcome: ReminderRan},
		{Text: "Review last month's open items and prepare a summary", Due: due(-1, 18, 0), Outcome: ReminderLate, Missed: 2},
		{Text: "Post draft announcement from local script", Due: due(0, 8, 0), Outcome: ReminderNotRun, Reason: ReminderReasonNotAllowed},
		{Text: "Check weekly plan usage", Due: due(0, 8, 30), Outcome: ReminderNotRun, Reason: ReminderReasonError},
		{Text: "Send the final quote to the vendor", Due: due(0, 9, 0), Outcome: ReminderHeld},
	}
}

func TestReminderNoteBehavior(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			r := c.Reminders

			for _, field := range []string{
				r.Heading[0], r.Heading[1],
				r.StateHeld, r.StateFailed, r.StateNotRun, r.StateLate, r.StateRan,
				r.LateCovered[0], r.RepeatedFailure[0], r.Recovered[0],
				r.ReasonNotAllowed, r.ReasonSignIn, r.ReasonError, r.ReasonFailedError,
				r.ApprovalHint, r.More[0], r.Untitled,
				r.TinySummary[0], r.TinyCount[0], r.TinyHeld[0], r.TinyFailed[0], r.TinyNotRun[0],
				r.TinyHeldTag[0], r.TinyFailedTag[0], r.TinyNotRunTag[0],
			} {
				if field == "" {
					t.Fatalf("empty ReminderLabels field in %q", lang)
				}
				lower := strings.ToLower(field)
				for _, bad := range []string{"엔진", "engine", "에이전트", "agent", "주인님", "비브", "$", "₩", "€", "£", "¥", "price", "bill"} {
					if strings.Contains(lower, bad) {
						t.Errorf("forbidden term %q in %q label %q", bad, lang, field)
					}
				}
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}

			if got := ReminderNote(f, ReminderNoteState{Now: now}); len(got) != 0 {
				t.Errorf("empty ReminderNote = %q, want nil", got)
			}

			items := sampleReminderItems(lang, now)
			orig := slices.Clone(items)
			out := ansi.Strip(strings.Join(ReminderNote(f, ReminderNoteState{Items: items, Now: now}), "\n"))
			if !slices.Equal(items, orig) {
				t.Fatal("ReminderNote mutated caller's Items slice")
			}
			iHeld := strings.Index(out, "! "+r.StateHeld)
			iNotRun := strings.Index(out, "✗ "+r.StateNotRun)
			iLate := strings.Index(out, "· "+r.StateLate)
			iRan := strings.Index(out, "✓ "+r.StateRan)
			if !(0 <= iHeld && iHeld < iNotRun && iNotRun < iLate && iLate < iRan) {
				t.Errorf("wrong outcome order (held=%d notRun=%d late=%d ran=%d):\n%s", iHeld, iNotRun, iLate, iRan, out)
			}
			if !strings.Contains(out, r.ApprovalHint) {
				t.Errorf("held item missing approval hint %q:\n%s", r.ApprovalHint, out)
			}
			if !strings.Contains(out, formatCount(r.LateCovered, 3)) {
				t.Errorf("late item with Missed=3 missing catch-up note:\n%s", out)
			}

			calm := ansi.Strip(strings.Join(ReminderNote(f, ReminderNoteState{
				Items: []ReminderNoteItem{
					{Text: "Check logs", Due: now.Add(-time.Hour), Outcome: ReminderRan},
					{Text: "Morning brief", Due: now.Add(-2 * time.Hour), Outcome: ReminderLate, Missed: 1},
				},
				Now: now,
			}), "\n"))
			if strings.Contains(calm, r.ApprovalHint) {
				t.Errorf("non-held ReminderNote should not print approval hint:\n%s", calm)
			}
			if strings.Contains(calm, "1") && strings.Contains(calm, formatCount(r.LateCovered, 1)) {
				t.Errorf("late item with Missed=1 should not print multi-due catch-up sub-line:\n%s", calm)
			}

			for _, tc := range []struct {
				reason ReminderNotRunReason
				want   string
			}{
				{ReminderReasonNotAllowed, r.ReasonNotAllowed},
				{ReminderReasonSignIn, r.ReasonSignIn},
				{ReminderReasonError, r.ReasonError},
				{"", r.ReasonError},
			} {
				got := ansi.Strip(strings.Join(ReminderNote(f, ReminderNoteState{
					Items: []ReminderNoteItem{{Text: "Task", Due: now.Add(-time.Hour), Outcome: ReminderNotRun, Reason: tc.reason}},
					Now:   now,
				}), "\n"))
				if !strings.Contains(got, tc.want) {
					t.Errorf("not_run reason %q missing %q:\n%s", tc.reason, tc.want, got)
				}
			}

			kst := time.FixedZone("KST", 9*3600)
			nowKST := time.Date(2026, 12, 7, 11, 0, 0, 0, kst)
			dueUTC := time.Date(2026, 12, 7, 0, 30, 0, 0, time.UTC)
			tzOut := ansi.Strip(strings.Join(ReminderNote(f, ReminderNoteState{
				Items: []ReminderNoteItem{{Text: "Morning check", Due: dueUTC, Outcome: ReminderRan}},
				Now:   nowKST,
			}), "\n"))
			if !strings.Contains(tzOut, "09:30") || strings.Contains(tzOut, "00:30") {
				t.Errorf("due time not rendered in Now's time zone (want 09:30):\n%s", tzOut)
			}

			many := ansi.Strip(strings.Join(ReminderNote(f, ReminderNoteState{Items: sampleReminderMany(lang, now), Now: now}), "\n"))
			wantMore := formatCount(r.More, 2)
			if !strings.Contains(many, wantMore) {
				t.Errorf("6-item ReminderNote missing %q:\n%s", wantMore, many)
			}

			allFive := []ReminderNoteItem{
				{Text: "Ran", Due: now.Add(-4 * time.Hour), Outcome: ReminderRan, RecoveredAfter: 3},
				{Text: "Late", Due: now.Add(-3 * time.Hour), Outcome: ReminderLate, Missed: 2},
				{Text: "NotRun", Due: now.Add(-2 * time.Hour), Outcome: ReminderNotRun, Reason: ReminderReasonSignIn},
				{Text: "Failed", Due: now.Add(-time.Hour), Outcome: ReminderFailed, Reason: ReminderReasonError, Repeats: 3},
				{Text: "Held", Due: now.Add(-30 * time.Minute), Outcome: ReminderHeld},
			}
			fourOrder := ansi.Strip(strings.Join(ReminderNote(f, ReminderNoteState{
				Items: []ReminderNoteItem{allFive[0], allFive[2], allFive[3], allFive[4]},
				Now:   now,
			}), "\n"))
			pHeld := strings.Index(fourOrder, "! "+r.StateHeld)
			pFailed := strings.Index(fourOrder, "✗ "+r.StateFailed)
			pNotRun := strings.Index(fourOrder, "✗ "+r.StateNotRun)
			pRan := strings.Index(fourOrder, "✓ "+r.StateRan)
			if !(0 <= pHeld && pHeld < pFailed && pFailed < pNotRun && pNotRun < pRan) {
				t.Errorf("wrong order with failed (held=%d failed=%d notRun=%d ran=%d):\n%s", pHeld, pFailed, pNotRun, pRan, fourOrder)
			}
			wantRepeatPrefix := strings.TrimSuffix(formatCount(r.RepeatedFailure, 3), ".")
			if !strings.Contains(fourOrder, wantRepeatPrefix) {
				t.Errorf("failed item with Repeats=3 missing %q:\n%s", wantRepeatPrefix, fourOrder)
			}
			if !strings.Contains(fourOrder, r.ReasonFailedError) {
				t.Errorf("failed item with error reason missing %q:\n%s", r.ReasonFailedError, fourOrder)
			}
			if !strings.Contains(fourOrder, formatCount(r.Recovered, 3)) {
				t.Errorf("recovered item with RecoveredAfter=3 missing %q:\n%s", formatCount(r.Recovered, 3), fourOrder)
			}

			failSignIn := ansi.Strip(strings.Join(ReminderNote(f, ReminderNoteState{
				Items: []ReminderNoteItem{{Text: "Sync", Due: now.Add(-time.Hour), Outcome: ReminderFailed, Reason: ReminderReasonSignIn, Repeats: 1}},
				Now:   now,
			}), "\n"))
			if !strings.Contains(failSignIn, r.ReasonSignIn) {
				t.Errorf("failed sign_in item missing %q:\n%s", r.ReasonSignIn, failSignIn)
			}
			if strings.Contains(failSignIn, strings.TrimSuffix(formatCount(r.RepeatedFailure, 1), ".")) {
				t.Errorf("Repeats=1 should not draw repeated failure text:\n%s", failSignIn)
			}

			lateRec := ansi.Strip(strings.Join(ReminderNote(f, ReminderNoteState{
				Items: []ReminderNoteItem{{Text: "Digest", Due: now.Add(-time.Hour), Outcome: ReminderLate, Missed: 2, RecoveredAfter: 1}},
				Now:   now,
			}), "\n"))
			if !strings.Contains(lateRec, formatCount(r.Recovered, 1)) || !strings.Contains(lateRec, formatCount(r.LateCovered, 2)) {
				t.Errorf("late recovered item missing recovery or catch-up copy:\n%s", lateRec)
			}

			tiny52 := f
			tiny52.Layout = Measure(52, 12)
			tinyFailOnly := ansi.Strip(strings.Join(ReminderNote(tiny52, ReminderNoteState{
				Items: []ReminderNoteItem{{Text: "Fail", Due: now, Outcome: ReminderFailed}},
				Now:   now,
			}), "\n"))
			if !strings.Contains(tinyFailOnly, formatCount(r.TinyFailed, 1)) {
				t.Errorf("Tiny single failed = %q, want %q", tinyFailOnly, formatCount(r.TinyFailed, 1))
			}
			tinyHeldFail := ansi.Strip(strings.Join(ReminderNote(tiny52, ReminderNoteState{
				Items: []ReminderNoteItem{
					{Text: "Held", Due: now, Outcome: ReminderHeld},
					{Text: "Fail", Due: now, Outcome: ReminderFailed},
				},
				Now: now,
			}), "\n"))
			if !strings.Contains(tinyHeldFail, formatCount(r.TinyFailedTag, 1)) {
				t.Errorf("Tiny held+failed = %q, want %q", tinyHeldFail, formatCount(r.TinyFailedTag, 1))
			}

			for _, sz := range [][2]int{{52, 12}, {32, 10}, {24, 8}} {
				tiny := f
				tiny.Layout = Measure(sz[0], sz[1])
				for _, rows := range [][]string{
					ReminderNote(tiny, ReminderNoteState{Items: items, Now: now}),
					ReminderNote(tiny, ReminderNoteState{Items: allFive, Now: now}),
					ReminderNote(tiny, ReminderNoteState{Items: []ReminderNoteItem{{Text: "Run", Due: now, Outcome: ReminderRan}}, Now: now}),
					ReminderNote(tiny, ReminderNoteState{Items: []ReminderNoteItem{{Text: "Fail", Due: now, Outcome: ReminderFailed}}, Now: now}),
					ReminderNote(tiny, ReminderNoteState{Items: []ReminderNoteItem{{Text: "Skip", Due: now, Outcome: ReminderNotRun}}, Now: now}),
				} {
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

func TestReminderNoteGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

	renderWidths := func(f Frame, lang string) string {
		items := sampleReminderItems(lang, now)
		many := sampleReminderMany(lang, now)
		singleRan := []ReminderNoteItem{items[0]}
		blocks := []string{
			strings.Join(ReminderNote(f, ReminderNoteState{Items: singleRan, Now: now}), "\n"),
			strings.Join(ReminderNote(f, ReminderNoteState{Items: items, Now: now}), "\n"),
			strings.Join(ReminderNote(f, ReminderNoteState{Items: many, Now: now}), "\n"),
		}
		return strings.Join(blocks, "\n\n")
	}

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			for _, w := range []int{64, 80, 120} {
				name := fmt.Sprintf("reminder-note-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					out := ansi.Strip(renderWidths(f, lang))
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

			t.Run("reminder-note-tiny-"+lang+"-52", func(t *testing.T) {
				f := Frame{Layout: Measure(52, 12), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				items := sampleReminderItems(lang, now)
				blocks := []string{
					strings.Join(ReminderNote(f, ReminderNoteState{Items: items, Now: now}), "\n"),
					strings.Join(ReminderNote(f, ReminderNoteState{Items: []ReminderNoteItem{items[2]}, Now: now}), "\n"),
					strings.Join(ReminderNote(f, ReminderNoteState{Items: []ReminderNoteItem{items[0]}, Now: now}), "\n"),
				}
				out := ansi.Strip(strings.Join(blocks, "\n\n"))
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > 52 {
						t.Errorf("row %d exceeds 52 cells (%d): %q", i+1, n, row)
					}
					if strings.HasSuffix(row, " ") {
						t.Errorf("row %d has trailing space: %q", i+1, row)
					}
				}
				checkPartsGolden(t, "reminder-note-tiny-"+lang+"-52", out)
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
			name := fmt.Sprintf("reminder-note-styled-%s-%s-80", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				out := strings.Join(ReminderNote(f, ReminderNoteState{Items: sampleReminderItems(tc.lang, now), Now: now}), "\n")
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

func sampleReminderOutcomes(lang string, now time.Time) (failed, repeat3, recovery3 ReminderNoteItem, mixed []ReminderNoteItem) {
	due := func(h, m int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	}
	if lang == "ko" {
		failed = ReminderNoteItem{Text: "매출 표 정리하기", Due: due(8, 0), Outcome: ReminderFailed, Reason: ReminderReasonError}
		repeat3 = ReminderNoteItem{Text: "주간 리포트 초안 보내기", Due: due(8, 30), Outcome: ReminderFailed, Reason: ReminderReasonSignIn, Repeats: 3}
		recovery3 = ReminderNoteItem{Text: "매일 아침 서버 상태 확인", Due: due(9, 0), Outcome: ReminderRan, RecoveredAfter: 3}
		mixed = []ReminderNoteItem{
			recovery3,
			{Text: "자동화 스크립트로 공지 초안 올리기", Due: due(7, 30), Outcome: ReminderNotRun, Reason: ReminderReasonNotAllowed},
			{Text: "매출 표 정리하기", Due: due(8, 0), Outcome: ReminderFailed, Reason: ReminderReasonError, Repeats: 3},
			{Text: "거래처에 최종 견적서 보내기", Due: due(9, 30), Outcome: ReminderHeld},
		}
		return
	}
	failed = ReminderNoteItem{Text: "Summarize daily sales sheet", Due: due(8, 0), Outcome: ReminderFailed, Reason: ReminderReasonError}
	repeat3 = ReminderNoteItem{Text: "Send the weekly report draft", Due: due(8, 30), Outcome: ReminderFailed, Reason: ReminderReasonSignIn, Repeats: 3}
	recovery3 = ReminderNoteItem{Text: "Check morning server health", Due: due(9, 0), Outcome: ReminderRan, RecoveredAfter: 3}
	mixed = []ReminderNoteItem{
		recovery3,
		{Text: "Post draft announcement from local script", Due: due(7, 30), Outcome: ReminderNotRun, Reason: ReminderReasonNotAllowed},
		{Text: "Summarize daily sales sheet", Due: due(8, 0), Outcome: ReminderFailed, Reason: ReminderReasonError, Repeats: 3},
		{Text: "Send the final quote to the vendor", Due: due(9, 30), Outcome: ReminderHeld},
	}
	return
}

func TestReminderNoteOutcomesGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

	renderOutcomes := func(f Frame, lang string) string {
		failed, repeat3, recovery3, mixed := sampleReminderOutcomes(lang, now)
		blocks := []string{
			strings.Join(ReminderNote(f, ReminderNoteState{Items: []ReminderNoteItem{failed}, Now: now}), "\n"),
			strings.Join(ReminderNote(f, ReminderNoteState{Items: []ReminderNoteItem{repeat3}, Now: now}), "\n"),
			strings.Join(ReminderNote(f, ReminderNoteState{Items: []ReminderNoteItem{recovery3}, Now: now}), "\n"),
			strings.Join(ReminderNote(f, ReminderNoteState{Items: mixed, Now: now}), "\n"),
		}
		return strings.Join(blocks, "\n\n")
	}

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			for _, w := range []int{64, 80, 120} {
				name := fmt.Sprintf("reminder-note-outcomes-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					out := ansi.Strip(renderOutcomes(f, lang))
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

			t.Run("reminder-note-outcomes-tiny-"+lang+"-52", func(t *testing.T) {
				f := Frame{Layout: Measure(52, 12), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				failed, _, _, mixed := sampleReminderOutcomes(lang, now)
				blocks := []string{
					strings.Join(ReminderNote(f, ReminderNoteState{Items: mixed, Now: now}), "\n"),
					strings.Join(ReminderNote(f, ReminderNoteState{Items: mixed[:3], Now: now}), "\n"),
					strings.Join(ReminderNote(f, ReminderNoteState{Items: []ReminderNoteItem{failed}, Now: now}), "\n"),
				}
				out := ansi.Strip(strings.Join(blocks, "\n\n"))
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > 52 {
						t.Errorf("row %d exceeds 52 cells (%d): %q", i+1, n, row)
					}
					if strings.HasSuffix(row, " ") {
						t.Errorf("row %d has trailing space: %q", i+1, row)
					}
				}
				checkPartsGolden(t, "reminder-note-outcomes-tiny-"+lang+"-52", out)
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
			name := fmt.Sprintf("reminder-note-outcomes-styled-%s-%s-80", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				_, _, _, mixed := sampleReminderOutcomes(tc.lang, now)
				out := strings.Join(ReminderNote(f, ReminderNoteState{Items: mixed, Now: now}), "\n")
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
