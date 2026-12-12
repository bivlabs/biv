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

func sampleMovedConversations(lang, oldFolder string) []MovedConversation {
	if lang == "ko" {
		return []MovedConversation{
			{Title: "서점 영업시간 페이지 만들기", OldFolder: oldFolder},
			{Title: "주말 배송 안내 문구 정리", OldFolder: oldFolder},
			{Title: "가게 사진 날짜별 정리", OldFolder: oldFolder},
		}
	}
	return []MovedConversation{
		{Title: "Bookshop hours page", OldFolder: oldFolder},
		{Title: "Weekend delivery note", OldFolder: oldFolder},
		{Title: "Sort shop photos by date", OldFolder: oldFolder},
	}
}

func renderStartWithMovedFolder(f Frame, s MovedFolderState, now time.Time) string {
	f.Full = true
	f.Folder = folder.Facts{Known: true, Files: 6, Kind: folder.Web}
	var notes []string
	for _, r := range MovedFolderNote(f, s) {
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

func renderMovedFolderListCard(f Frame, lang string, paths []string) string {
	t := f.Theme
	title := "Conversations"
	hint := "Enter Open  ↑↓ Move  Esc Close"
	rowTitle := "Bookshop hours page"
	if lang == "ko" {
		title = "대화 목록"
		hint = "Enter 열기  ↑↓ 이동  Esc 닫기"
		rowTitle = "서점 영업시간 페이지 만들기"
	}
	var body []string
	for i, p := range paths {
		prefix := "·   "
		if i == 0 {
			prefix = "✓ ▸ "
		}
		body = append(body, prefix+rowTitle)
		if sub := MovedFolderRowLine(f, p); sub != "" {
			body = append(body, sub)
		}
	}
	card, _ := f.Card(title, fmt.Sprintf("%d", len(paths)), hint, body, 0, f.Height-4, t.Accent)
	return strings.Join(card, "\n")
}

func TestMovedFolderBehavior(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("HOME", "/Users/tester")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			m := c.MovedFolder

			for _, field := range []string{
				m.HeadingOne, m.HeadingMany, m.HeadingFallback,
				m.ContinueHint, m.More[0], m.Untitled, m.RowLabel, m.TinySummary[0],
			} {
				if field == "" {
					t.Fatalf("empty MovedFolderLabels field in %q", lang)
				}
				lower := strings.ToLower(field)
				for _, bad := range []string{"엔진", "engine", "에이전트", "agent", "주인님", "비브", "$", "₩", "€", "£", "¥"} {
					if strings.Contains(lower, bad) {
						t.Errorf("forbidden term %q in %q label %q", bad, lang, field)
					}
				}
			}
			if strings.Contains(m.ContinueHint, "?") {
				t.Errorf("ContinueHint must be a quiet note, not a question: %q", m.ContinueHint)
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			oldFolder := "/Users/tester/projects/bookshop-old"
			convs := sampleMovedConversations(lang, oldFolder)

			if got := MovedFolderNote(f, MovedFolderState{}); len(got) != 0 {
				t.Errorf("empty MovedFolderNote = %q, want nil", got)
			}

			one := ansi.Strip(strings.Join(MovedFolderNote(f, MovedFolderState{Conversations: convs[:1]}), "\n"))
			for _, want := range []string{"~/projects/bookshop-old", convs[0].Title, m.ContinueHint} {
				if !strings.Contains(one, want) {
					t.Errorf("one-title MovedFolderNote missing %q:\n%s", want, one)
				}
			}
			if strings.Contains(one, "?") {
				t.Errorf("MovedFolderNote must not ask a question:\n%s", one)
			}

			moreOut := ansi.Strip(strings.Join(MovedFolderNote(f, MovedFolderState{Conversations: convs, More: 2}), "\n"))
			for _, want := range []string{convs[0].Title, convs[1].Title, convs[2].Title, formatCount(m.More, 2), m.ContinueHint} {
				if !strings.Contains(moreOut, want) {
					t.Errorf("three+more MovedFolderNote missing %q:\n%s", want, moreOut)
				}
			}

			five := append(append([]MovedConversation(nil), convs...),
				MovedConversation{Title: "Fourth", OldFolder: oldFolder},
				MovedConversation{Title: "Fifth", OldFolder: oldFolder},
			)
			fiveOut := ansi.Strip(strings.Join(MovedFolderNote(f, MovedFolderState{Conversations: five}), "\n"))
			if strings.Contains(fiveOut, "Fourth") || !strings.Contains(fiveOut, formatCount(m.More, 2)) {
				t.Errorf("5-item MovedFolderNote should cap at 3 and fold 2 into More:\n%s", fiveOut)
			}

			multi := []MovedConversation{
				{Title: convs[0].Title, OldFolder: "/Users/tester/projects/alpha"},
				{Title: convs[1].Title, OldFolder: "/Users/tester/projects/beta"},
			}
			multiOut := ansi.Strip(strings.Join(MovedFolderNote(f, MovedFolderState{Conversations: multi}), "\n"))
			if !strings.Contains(multiOut, m.HeadingFallback) {
				t.Errorf("multi-folder MovedFolderNote missing %q:\n%s", m.HeadingFallback, multiOut)
			}

			if got := MovedFolderRowLine(f, ""); got != "" {
				t.Errorf("empty MovedFolderRowLine = %q, want empty", got)
			}
			row80 := ansi.Strip(MovedFolderRowLine(f, oldFolder))
			if !strings.Contains(row80, m.RowLabel) || !strings.Contains(row80, "~/projects/bookshop-old") || strings.Contains(row80, "/Users/tester") {
				t.Errorf("80-col MovedFolderRowLine = %q", row80)
			}

			narrow := Frame{Layout: Measure(64, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			deepPath := "/Users/tester/Documents/clients/2026/spring/neighborhood-bookshop-old"
			row64 := ansi.Strip(MovedFolderRowLine(narrow, deepPath))
			if !strings.Contains(row64, "neighborhood-bookshop-old") {
				t.Errorf("64-col MovedFolderRowLine dropped tail:\n%s", row64)
			}
			if n := ansi.StringWidth(row64); n > narrow.Block-4 {
				t.Errorf("64-col MovedFolderRowLine exceeds card width %d (%d): %q", narrow.Block-4, n, row64)
			}

			otherUser := "/Users/tester2/work/bookshop-old"
			otherRow := ansi.Strip(MovedFolderRowLine(f, otherUser))
			if strings.Contains(otherRow, "~") || !strings.Contains(otherRow, otherUser) {
				t.Errorf("non-HOME path corrupted: %q", otherRow)
			}

			tiny := Frame{Layout: Measure(52, 12), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			if got := MovedFolderRowLine(tiny, oldFolder); got != "" {
				t.Errorf("Tiny MovedFolderRowLine = %q, want empty", got)
			}
			tinyRows := MovedFolderNote(tiny, MovedFolderState{Conversations: convs, More: 2})
			if len(tinyRows) != 2 {
				t.Errorf("Tiny MovedFolderNote got %d rows, want 2", len(tinyRows))
			}
			for _, r := range tinyRows {
				if n := ansi.StringWidth(r); n > 52 {
					t.Errorf("Tiny MovedFolderNote overflow (%d): %q", n, ansi.Strip(r))
				}
			}
		})
	}
}

func TestMovedFolderGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("HOME", "/Users/tester")
	now := time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC)
	oldFolder := "/Users/tester/projects/bookshop-old"
	deepFolder := "/Users/tester/Documents/clients/2026/spring/neighborhood-bookshop-old"
	outsideFolder := "/opt/archive/bookshop-v1"

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			convs := sampleMovedConversations(lang, oldFolder)
			for _, sz := range [][2]int{{64, 24}, {80, 24}} {
				w, h := sz[0], sz[1]
				f := Frame{Layout: Measure(w, h), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}

				for _, sc := range []struct {
					name  string
					state MovedFolderState
				}{
					{"one", MovedFolderState{Conversations: convs[:1]}},
					{"three", MovedFolderState{Conversations: convs}},
					{"more", MovedFolderState{Conversations: convs, More: 2}},
				} {
					gname := fmt.Sprintf("moved-folder-start-%s-%s-%dx%d", sc.name, lang, w, h)
					t.Run(gname, func(t *testing.T) {
						frame := ansi.Strip(renderStartWithMovedFolder(f, sc.state, now))
						rows := strings.Split(frame, "\n")
						if len(rows) != h {
							t.Fatalf("got %d rows, want %d", len(rows), h)
						}
						for i, row := range rows {
							if n := ansi.StringWidth(row); n > w {
								t.Errorf("row %d exceeds %d cells (%d): %q", i+1, w, n, row)
							}
							if strings.HasSuffix(row, " ") {
								t.Errorf("row %d has trailing space: %q", i+1, row)
							}
						}
						checkPartsGolden(t, gname, frame)
					})
				}

				listName := fmt.Sprintf("moved-folder-row-%s-%dx%d", lang, w, h)
				t.Run(listName, func(t *testing.T) {
					card := ansi.Strip(renderMovedFolderListCard(f, lang, []string{oldFolder, deepFolder, outsideFolder}))
					for i, row := range strings.Split(card, "\n") {
						if n := ansi.StringWidth(row); n > w {
							t.Errorf("row %d exceeds %d cells (%d): %q", i+1, w, n, row)
						}
						if strings.HasSuffix(row, " ") {
							t.Errorf("row %d has trailing space: %q", i+1, row)
						}
					}
					checkPartsGolden(t, listName, card)
				})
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
			name := fmt.Sprintf("moved-folder-styled-%s-%s-80x24", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				convs := sampleMovedConversations(tc.lang, oldFolder)
				out := strings.Join([]string{
					strings.Join(MovedFolderNote(f, MovedFolderState{Conversations: convs, More: 2}), "\n"),
					renderMovedFolderListCard(f, tc.lang, []string{oldFolder, deepFolder}),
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
