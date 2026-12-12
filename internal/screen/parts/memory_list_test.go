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

func sampleMemoryRows(lang string, now time.Time) []MemoryRow {
	if lang == "ko" {
		return []MemoryRow{
			{
				Text:   "답변은 짧고 핵심만 먼저 알려 줘",
				Origin: "said",
				Scope:  "user",
				Since:  now.Add(-2 * time.Hour),
				Always: true,
			},
			{
				Text:     "표를 만들 때 CSV 파일도 함께 저장해요",
				Origin:   "worked_out",
				Scope:    "workspace",
				Since:    now.AddDate(0, 0, -1),
				Evidence: []string{"표는 항상 CSV로도 같이 저장해 줘", "이번 달 지출 표도 CSV로 뽑아 줘"},
				Always:   true,
			},
			{
				Text:   "이 폴더는 우리 동네 서점 안내 페이지 작업 폴더예요",
				Origin: "seen",
				Scope:  "workspace",
				Since:  now.AddDate(0, 0, -3),
				Always: false,
				Stale:  true,
			},
			{
				Text:      "주말 일정은 캘린더 대신 목록으로 정리해 줘",
				Origin:    "said",
				Scope:     "user",
				Since:     now.AddDate(0, 0, -8),
				Always:    true,
				Forgotten: true,
			},
		}
	}
	return []MemoryRow{
		{
			Text:   "Keep answers short with the takeaway first",
			Origin: "said",
			Scope:  "user",
			Since:  now.Add(-2 * time.Hour),
			Always: true,
		},
		{
			Text:     "Save tables as CSV alongside the main file",
			Origin:   "worked_out",
			Scope:    "workspace",
			Since:    now.AddDate(0, 0, -1),
			Evidence: []string{"Always save tables as CSV too", "Export this month's budget as CSV as well"},
			Always:   true,
		},
		{
			Text:   "This folder holds the neighborhood bookshop info page",
			Origin: "seen",
			Scope:  "workspace",
			Since:  now.AddDate(0, 0, -3),
			Always: false,
			Stale:  true,
		},
		{
			Text:      "Show weekend plans as a list instead of a calendar",
			Origin:    "said",
			Scope:     "user",
			Since:     now.AddDate(0, 0, -8),
			Always:    true,
			Forgotten: true,
		},
	}
}

func sampleManyMemoryRows(lang string, now time.Time) []MemoryRow {
	base := sampleMemoryRows(lang, now)
	if lang == "ko" {
		extra := []MemoryRow{
			{Text: "문서 파일 이름 앞에 날짜를 붙여 줘", Origin: "said", Scope: "user", Since: now.AddDate(0, 0, -4), Always: true},
			{Text: "이 폴더의 안내 문구는 부드러운 존댓말로 써 줘", Origin: "said", Scope: "workspace", Since: now.AddDate(0, 0, -5), Always: true},
			{Text: "사진 정리 전에는 항상 원본 사본을 남겨요", Origin: "worked_out", Scope: "user", Since: now.AddDate(0, 0, -6), Evidence: []string{"사진 옮길 때 원본은 따로 남겨 둬"}, Always: false},
			{Text: "거래처 메일은 보내기 전에 꼭 먼저 보여 줘", Origin: "said", Scope: "user", Since: now.AddDate(0, 0, -10), Always: true},
			{Text: "주간 요약은 금요일 오후 기준으로 정리해 줘", Origin: "said", Scope: "workspace", Since: now.AddDate(0, 0, -12), Always: false},
			{Text: "새 페이지는 모바일 화면부터 먼저 확인해요", Origin: "worked_out", Scope: "workspace", Since: now.AddDate(0, 0, -14), Evidence: []string{"페이지 만들면 폰에서 먼저 봐 줘"}, Always: true},
		}
		return append(base, extra...)
	}
	extra := []MemoryRow{
		{Text: "Prefix document filenames with the date", Origin: "said", Scope: "user", Since: now.AddDate(0, 0, -4), Always: true},
		{Text: "Use a warm, plain tone for copy in this folder", Origin: "said", Scope: "workspace", Since: now.AddDate(0, 0, -5), Always: true},
		{Text: "Keep an original copy before sorting photos", Origin: "worked_out", Scope: "user", Since: now.AddDate(0, 0, -6), Evidence: []string{"Always leave an original copy when moving photos"}, Always: false},
		{Text: "Always show client emails before sending them", Origin: "said", Scope: "user", Since: now.AddDate(0, 0, -10), Always: true},
		{Text: "Wrap up weekly summaries as of Friday afternoon", Origin: "said", Scope: "workspace", Since: now.AddDate(0, 0, -12), Always: false},
		{Text: "Check the mobile screen first on every new page", Origin: "worked_out", Scope: "workspace", Since: now.AddDate(0, 0, -14), Evidence: []string{"Always check new pages on a phone screen first"}, Always: true},
	}
	return append(base, extra...)
}

func TestMemoryListCopyDerived(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			m := c.MemoryList

			for _, field := range []string{
				m.Title, m.Loading, m.LoadingShort,
				m.EmptyTitle, m.EmptyBody,
				m.OriginSaid, m.OriginWorkedOut, m.OriginSeen, m.OriginOther,
				m.ScopeUser, m.ScopeFolder,
				m.WhenRelevant, m.MayBeOutdated, m.Forgotten,
				m.EvidenceLabel, m.UntitledNote,
				m.Today, m.Yesterday,
				m.ActionChange, m.ActionForget, m.ActionBringBack,
				m.MoveHint, m.ActionsHint, m.SwitchActionHint, m.RunActionHint,
				m.CloseEsc, m.BackEsc, m.StatusList, m.StatusLoading,
				m.ForgotNotice, m.BroughtBackNotice, m.ChangeNotice, m.UnavailableNote,
				c.Handoff.LastTime, c.Handoff.NextWas,
				m.Count[0], m.ForgottenCount[0], m.MoreEvidence[0],
				m.MoreAbove[0], m.MoreBelow[0], m.ForgotCascade[0], m.BroughtBackCascade[0], c.MemoryUsed[0], c.MemoryUsedHint[0],
			} {
				if field == "" {
					t.Fatalf("empty MemoryList/Handoff/MemoryUsed label in %q", lang)
				}
				if strings.Contains(field, "엔진") || strings.Contains(field, "주인님") || strings.Contains(field, "비브") {
					t.Errorf("forbidden term in %q label %q", lang, field)
				}
			}

			if m.OriginLabel("said") != m.OriginSaid || m.OriginLabel("worked_out") != m.OriginWorkedOut ||
				m.OriginLabel("seen") != m.OriginSeen || m.OriginLabel("other") != m.OriginOther {
				t.Errorf("unexpected OriginLabel mapping for %q", lang)
			}
			if m.OriginSaid == m.OriginWorkedOut || m.OriginSaid == m.OriginSeen || m.OriginWorkedOut == m.OriginSeen {
				t.Errorf("origin text marks must be distinct in %q", lang)
			}
			if m.ScopeLabel("user") != m.ScopeUser || m.ScopeLabel("workspace") != m.ScopeFolder || m.ScopeLabel("unknown") != "" {
				t.Errorf("unexpected ScopeLabel mapping for %q", lang)
			}

			if got := m.ForgotSummary(0); got != m.ForgotNotice {
				t.Errorf("ForgotSummary(0) = %q, want %q", got, m.ForgotNotice)
			}
			if got, want := m.ForgotSummary(1), formatCount(m.ForgotCascade, 1); got != want {
				t.Errorf("ForgotSummary(1) = %q, want %q", got, want)
			}
			if got, want := m.ForgotSummary(3), formatCount(m.ForgotCascade, 3); got != want {
				t.Errorf("ForgotSummary(3) = %q, want %q", got, want)
			}
			if got := m.BroughtBackSummary(0); got != m.BroughtBackNotice {
				t.Errorf("BroughtBackSummary(0) = %q, want %q", got, m.BroughtBackNotice)
			}
			if got, want := m.BroughtBackSummary(1), formatCount(m.BroughtBackCascade, 1); got != want {
				t.Errorf("BroughtBackSummary(1) = %q, want %q", got, want)
			}
			if got, want := m.BroughtBackSummary(3), formatCount(m.BroughtBackCascade, 3); got != want {
				t.Errorf("BroughtBackSummary(3) = %q, want %q", got, want)
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			rows := sampleMemoryRows(lang, now)

			frame := ansi.Strip(f.MemoryListFrame("bookshop", false, MemoryListState{Rows: rows, Selected: 0, Now: now}, ""))
			for _, want := range []string{
				m.Title, m.OriginSaid, m.OriginWorkedOut, m.OriginSeen,
				m.ScopeUser, m.ScopeFolder, m.EvidenceLabel, rows[1].Evidence[0],
				m.WhenRelevant, m.MayBeOutdated, m.Forgotten, m.CloseEsc,
			} {
				if !strings.Contains(frame, want) {
					t.Errorf("mixed frame missing %q:\n%s", want, frame)
				}
			}
			for _, raw := range []string{"worked_out", "workspace"} {
				if strings.Contains(frame, raw) {
					t.Errorf("frame leaked raw wire token %q:\n%s", raw, frame)
				}
			}

			if MemoryRowActionCount(rows[0]) != 2 || MemoryRowActionCount(rows[1]) != 2 || MemoryRowActionCount(rows[3]) != 1 {
				t.Errorf("unexpected MemoryRowActionCount values")
			}
			saidActions := ansi.Strip(f.MemoryListFrame("bookshop", false, MemoryListState{Rows: rows, Selected: 0, Action: 1, Now: now}, ""))
			if !strings.Contains(saidActions, m.ActionChange) || !strings.Contains(saidActions, m.ActionForget) || !strings.Contains(saidActions, m.BackEsc) {
				t.Errorf("said row actions missing expected copy:\n%s", saidActions)
			}
			forgottenActions := ansi.Strip(f.MemoryListFrame("bookshop", false, MemoryListState{Rows: rows, Selected: 3, Action: 1, Now: now}, ""))
			if !strings.Contains(forgottenActions, m.ActionBringBack) || strings.Contains(forgottenActions, m.ActionForget) {
				t.Errorf("forgotten row actions mismatch:\n%s", forgottenActions)
			}

			emptyFrame := ansi.Strip(f.MemoryListFrame("bookshop", false, MemoryListState{Now: now}, ""))
			emptyFlat := strings.Join(strings.Fields(emptyFrame), " ")
			if !strings.Contains(emptyFlat, m.EmptyTitle) || !strings.Contains(emptyFlat, m.EmptyBody) {
				t.Errorf("empty frame missing expected copy:\n%s", emptyFrame)
			}
			loadingFrame := ansi.Strip(f.MemoryListFrame("bookshop", false, MemoryListState{Loading: true, Now: now}, ""))
			if !strings.Contains(loadingFrame, m.Loading) || !strings.Contains(loadingFrame, m.StatusLoading) {
				t.Errorf("loading frame missing expected copy:\n%s", loadingFrame)
			}

			many := sampleManyMemoryRows(lang, now)
			scrolledState := MemoryListState{Rows: many, Selected: 6, Top: 0, Action: 1, Now: now}
			top, count := f.MemoryListVisible(scrolledState, "")
			if count <= 0 || scrolledState.Selected < top || scrolledState.Selected >= top+count {
				t.Errorf("MemoryListVisible failed to keep Selected=%d visible: top=%d count=%d", scrolledState.Selected, top, count)
			}

			big := make([]MemoryRow, 1024)
			for i := range big {
				big[i] = MemoryRow{Text: fmt.Sprintf("Note %d", i+1), Origin: "said", Scope: "user", Since: now, Always: true}
			}
			for _, tc := range [][2]int{{0, 0}, {500, 502}, {0, 900}, {1000, 1023}} {
				st := MemoryListState{Rows: big, Top: tc[0], Selected: tc[1], Now: now}
				blocks, top, end := f.layoutMemoryWindow(st, 18)
				if tc[1] < top || tc[1] >= end {
					t.Errorf("big list top=%d sel=%d outside [%d,%d)", tc[0], tc[1], top, end)
				}
				if len(blocks) > 24 {
					t.Errorf("big list top=%d sel=%d rendered %d rows, expected O(visible)", tc[0], tc[1], len(blocks))
				}
			}

			active := f
			active.ControlActive = true
			for _, st := range []MemoryListState{
				{Loading: true, Now: now},
				{Now: now},
				{Rows: rows, Selected: 0, Now: now},
				{Rows: rows, Selected: 0, Action: 1, Now: now},
			} {
				foot := ansi.Strip(active.MemoryListFooter(st))
				if !strings.Contains(foot, c.StopControl) {
					t.Errorf("active control footer missing %q: %q", c.StopControl, foot)
				}
			}

			for _, sz := range [][2]int{{52, 12}, {80, 10}, {24, 8}} {
				tiny := f
				tiny.Layout = Measure(sz[0], sz[1])
				got := tiny.MemoryListFrame("bookshop", false, MemoryListState{Rows: rows, Selected: 0, Now: now}, "")
				if got != tiny.TinyNotice() {
					t.Errorf("Tiny %dx%d got %q, want TinyNotice %q", sz[0], sz[1], got, tiny.TinyNotice())
				}
				if ansi.StringWidth(got) > sz[0] {
					t.Errorf("Tiny %dx%d overflow: %q", sz[0], sz[1], got)
				}
			}

			if got := f.MemoryUsedLine(0); got != "" {
				t.Errorf("MemoryUsedLine(0) = %q, want empty", got)
			}
			narrow := f
			narrow.Layout = Measure(64, 24)
			for _, n := range []int{1, 3} {
				got := ansi.Strip(f.MemoryUsedLine(n))
				wantShort := formatCount(c.MemoryUsed, n)
				wantHint := formatCount(c.MemoryUsedHint, n)
				if !strings.Contains(got, wantShort) || !strings.Contains(got, wantHint) {
					t.Errorf("MemoryUsedLine(%d) at 80 = %q, want %q and %q", n, got, wantShort, wantHint)
				}
				gotNarrow := ansi.Strip(narrow.MemoryUsedLine(n))
				if !strings.Contains(gotNarrow, wantShort) || strings.Contains(gotNarrow, "…") {
					t.Errorf("MemoryUsedLine(%d) at 64 = %q, want clean short %q without ellipsis", n, gotNarrow, wantShort)
				}
			}
		})
	}
}

func TestMemoryListGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)

	type scene struct {
		name  string
		state func(lang string) MemoryListState
		sizes [][2]int
	}
	scenes := []scene{
		{
			name:  "empty",
			state: func(string) MemoryListState { return MemoryListState{Now: now} },
			sizes: [][2]int{{80, 24}},
		},
		{
			name:  "loading",
			state: func(string) MemoryListState { return MemoryListState{Loading: true, Now: now} },
			sizes: [][2]int{{80, 24}},
		},
		{
			name: "mixed",
			state: func(lang string) MemoryListState {
				return MemoryListState{Rows: sampleMemoryRows(lang, now), Selected: 0, Now: now}
			},
			sizes: [][2]int{{64, 24}, {80, 24}, {120, 36}},
		},
		{
			name: "actions-said",
			state: func(lang string) MemoryListState {
				return MemoryListState{Rows: sampleMemoryRows(lang, now), Selected: 0, Action: 1, Now: now}
			},
			sizes: [][2]int{{80, 24}},
		},
		{
			name: "actions-worked-out",
			state: func(lang string) MemoryListState {
				return MemoryListState{Rows: sampleMemoryRows(lang, now), Selected: 1, Action: 2, Now: now}
			},
			sizes: [][2]int{{64, 24}, {80, 24}},
		},
		{
			name: "actions-forgotten",
			state: func(lang string) MemoryListState {
				return MemoryListState{Rows: sampleMemoryRows(lang, now), Selected: 3, Action: 1, Now: now}
			},
			sizes: [][2]int{{80, 24}},
		},
		{
			name: "scrolled",
			state: func(lang string) MemoryListState {
				return MemoryListState{Rows: sampleManyMemoryRows(lang, now), Selected: 3, Top: 2, Now: now}
			},
			sizes: [][2]int{{64, 24}, {80, 24}},
		},
		{
			name: "notice",
			state: func(lang string) MemoryListState {
				rows := sampleMemoryRows(lang, now)
				rows[0].Forgotten = true
				return MemoryListState{
					Rows:     rows,
					Selected: 0,
					Notice:   Words(lang).MemoryList.ForgotSummary(1),
					Now:      now,
				}
			},
			sizes: [][2]int{{64, 24}, {80, 24}},
		},
		{
			name: "notice-brought-back",
			state: func(lang string) MemoryListState {
				rows := sampleMemoryRows(lang, now)
				return MemoryListState{
					Rows:     rows,
					Selected: 0,
					Notice:   Words(lang).MemoryList.BroughtBackSummary(1),
					Now:      now,
				}
			},
			sizes: [][2]int{{64, 24}, {80, 24}},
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
}

func TestMemoryListStyledGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "")
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)

	cases := []struct {
		name  string
		lang  string
		state func(lang string) MemoryListState
	}{
		{
			name: "mixed",
			lang: "ko",
			state: func(lang string) MemoryListState {
				return MemoryListState{Rows: sampleMemoryRows(lang, now), Selected: 0, Now: now}
			},
		},
		{
			name: "mixed",
			lang: "en",
			state: func(lang string) MemoryListState {
				return MemoryListState{Rows: sampleMemoryRows(lang, now), Selected: 0, Now: now}
			},
		},
		{
			name: "actions-worked-out",
			lang: "ko",
			state: func(lang string) MemoryListState {
				return MemoryListState{Rows: sampleMemoryRows(lang, now), Selected: 1, Action: 2, Now: now}
			},
		},
		{
			name: "notice",
			lang: "en",
			state: func(lang string) MemoryListState {
				rows := sampleMemoryRows(lang, now)
				rows[0].Forgotten = true
				return MemoryListState{
					Rows:     rows,
					Selected: 0,
					Notice:   Words(lang).MemoryList.ForgotSummary(1),
					Now:      now,
				}
			},
		},
	}

	for _, tc := range cases {
		for _, mode := range []struct {
			name string
			dark bool
		}{{"dark", true}, {"light", false}} {
			gname := fmt.Sprintf("memory-list-styled-%s-%s-%s-80x24", tc.name, mode.name, tc.lang)
			t.Run(gname, func(t *testing.T) {
				t.Setenv("BIV_THEME", mode.name)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, mode.dark)}
				frame := f.MemoryListFrame("bookshop", false, tc.state(tc.lang), "")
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
				checkPartsGolden(t, gname, frame)
			})
		}
	}
}

func TestMemoryRowsGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")

	renderRows := func(f Frame) string {
		lines := []string{f.MemoryUsedLine(1), f.MemoryUsedLine(3)}
		return strings.Join(lines, "\n")
	}

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			for _, w := range []int{64, 80, 120} {
				name := fmt.Sprintf("memory-rows-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					out := ansi.Strip(renderRows(f))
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
	})

	t.Run("styled", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		for _, tc := range []struct {
			lang, mode string
			dark       bool
		}{{"ko", "dark", true}, {"en", "light", false}} {
			name := fmt.Sprintf("memory-rows-styled-%s-%s-80", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				out := renderRows(f)
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled rows missing ANSI color sequences")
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
