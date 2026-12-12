package parts

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/screen/folder"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func sampleLastTime(lang string, now time.Time) LastTimeState {
	if lang == "ko" {
		return LastTimeState{
			Did:  "서점 안내 페이지 초안을 만들고 모바일 화면까지 확인했어요.",
			Next: "영업시간 표와 오시는 길 지도 링크를 넣기",
			At:   now.AddDate(0, 0, -1).Add(-2 * time.Hour),
			Now:  now,
		}
	}
	return LastTimeState{
		Did:  "Drafted the bookshop info page and checked the mobile view.",
		Next: "Add the opening hours table and map directions link",
		At:   now.AddDate(0, 0, -1).Add(-2 * time.Hour),
		Now:  now,
	}
}

func sampleLastTimeLong(lang string, now time.Time) LastTimeState {
	if lang == "ko" {
		return LastTimeState{
			Did:  "우리 동네 작은 서점 소개 페이지 초안을 만들고 모바일 화면에서도 글자 크기와 여백이 어색하지 않게 다듬은 뒤 실제 브라우저에서 메뉴 버튼과 링크 동작까지 꼼꼼하게 확인했어요.",
			Next: "영업시간 표에 일요일과 공휴일 휴무 안내를 함께 넣고 오시는 길 아래 가장 가까운 버스 정류장 번호와 지도 링크를 연결해서 모바일에서 다시 확인하기",
			At:   now.AddDate(0, 0, -3),
			Now:  now,
		}
	}
	return LastTimeState{
		Did:  "Drafted the neighborhood bookshop info page, tuned the typography and spacing so it reads comfortably on a phone screen, and checked every navigation link and image in a real browser.",
		Next: "Add Sunday and holiday closing hours to the opening hours table, list the nearest bus stop under directions with a working map link, and verify both desktop and phone views again",
		At:   now.AddDate(0, 0, -3),
		Now:  now,
	}
}

func renderStartWithLastTime(f Frame, s LastTimeState, now time.Time) string {
	f.Full = true
	f.Folder = folder.Facts{Known: true, Files: 6, Kind: folder.Web}
	var notes []string
	for _, r := range LastTimeNote(f, s) {
		notes = append(notes, strings.TrimPrefix(r, "  "))
	}
	header := f.Header("bookshop", "", false)
	if !hasSurface(f.Theme.Bar) {
		connected := "Connected"
		if f.Copy.Usage.Korean {
			connected = "연결됨"
		}
		header = f.Header("bookshop", connected, false)
	}
	footer := f.Footer("bookshop", false, nil, now)
	room := max(1, f.Height-len(header)-1)
	body, marked := f.Empty("bookshop", false, notes, room+len(header), 0, now)
	if marked {
		header = nil
	}
	return f.Join(header, body, nil, []string{footer}, true)
}

func TestLastTimeCopyDerived(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 6, 20, 50, 0, 0, time.UTC)

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}

			if got := LastTimeNote(f, LastTimeState{Now: now}); len(got) != 0 {
				t.Errorf("empty LastTimeNote = %q, want nil", got)
			}

			st := sampleLastTime(lang, now)
			both := ansi.Strip(strings.Join(LastTimeNote(f, st), "\n"))
			wantTime := formatRelativeTime(st.At, st.Now, c.Time)
			for _, want := range []string{c.Handoff.LastTime, c.Handoff.NextWas, wantTime} {
				if !strings.Contains(both, want) {
					t.Errorf("LastTimeNote missing %q:\n%s", want, both)
				}
			}
			if strings.Contains(both, "?") {
				t.Errorf("LastTimeNote must be a note, not a question:\n%s", both)
			}

			noNext := st
			noNext.Next = ""
			onlyDid := ansi.Strip(strings.Join(LastTimeNote(f, noNext), "\n"))
			if strings.Contains(onlyDid, c.Handoff.NextWas) {
				t.Errorf("no-next LastTimeNote printed %q:\n%s", c.Handoff.NextWas, onlyDid)
			}

			narrow := f
			narrow.Layout = Measure(64, 24)
			longRows := LastTimeNote(narrow, sampleLastTimeLong(lang, now))
			if len(longRows) > 4 {
				t.Errorf("long LastTimeNote produced %d rows, want <=4:\n%s", len(longRows), strings.Join(longRows, "\n"))
			}
			for _, r := range longRows {
				if ansi.StringWidth(r) > 64 {
					t.Errorf("long LastTimeNote overflow at 64 cols: %q", r)
				}
			}

			tiny := f
			tiny.Layout = Measure(48, 12)
			tinyRows := LastTimeNote(tiny, st)
			if len(tinyRows) != 2 {
				t.Fatalf("tiny LastTimeNote got %d rows, want 2", len(tinyRows))
			}
			for _, r := range tinyRows {
				if ansi.StringWidth(r) > 48 {
					t.Errorf("tiny LastTimeNote overflow: %q", r)
				}
			}
		})
	}
}

func TestLastTimeGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 6, 20, 50, 0, 0, time.UTC)

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			st := sampleLastTime(lang, now)
			noNext := st
			noNext.Next = ""
			longSt := sampleLastTimeLong(lang, now)

			for _, w := range []int{64, 80, 120} {
				name := fmt.Sprintf("last-time-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					blocks := []string{
						strings.Join(LastTimeNote(f, st), "\n"),
						strings.Join(LastTimeNote(f, noNext), "\n"),
						strings.Join(LastTimeNote(f, longSt), "\n"),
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

			t.Run("last-time-start-"+lang+"-80x24", func(t *testing.T) {
				f := Frame{Layout: Measure(80, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				frame := ansi.Strip(renderStartWithLastTime(f, st, now))
				rows := strings.Split(frame, "\n")
				if len(rows) != 24 {
					t.Fatalf("got %d rows, want 24", len(rows))
				}
				for i, row := range rows {
					if n := ansi.StringWidth(row); n > 80 {
						t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, row)
					}
					if strings.HasSuffix(row, " ") {
						t.Errorf("row %d has trailing space: %q", i+1, row)
					}
				}
				checkPartsGolden(t, "last-time-start-"+lang+"-80x24", frame)
			})

			t.Run("last-time-tiny-"+lang, func(t *testing.T) {
				f := Frame{Layout: Measure(48, 12), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				blocks := []string{
					strings.Join(LastTimeNote(f, st), "\n"),
					strings.Join(LastTimeNote(f, noNext), "\n"),
				}
				out := ansi.Strip(strings.Join(blocks, "\n\n"))
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > 48 {
						t.Errorf("tiny row %d exceeds 48 cells (%d): %q", i+1, n, row)
					}
					if strings.HasSuffix(row, " ") {
						t.Errorf("tiny row %d has trailing space: %q", i+1, row)
					}
				}
				checkPartsGolden(t, "last-time-tiny-"+lang+"-48x12", out)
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
			name := fmt.Sprintf("last-time-styled-%s-%s-80", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				out := strings.Join(LastTimeNote(f, sampleLastTime(tc.lang, now)), "\n")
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
