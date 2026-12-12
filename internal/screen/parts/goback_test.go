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

func sampleGoBackOne(lang string, now time.Time) GoBackState {
	text := "Build a simple page with our neighborhood bookshop hours and directions"
	if lang == "ko" {
		text = "우리 동네 서점 영업시간과 오시는 길 안내 페이지를 만들어 줘"
	}
	at := now.Add(-4 * time.Minute)
	return GoBackState{
		Rows: []GoBackRow{
			{Text: text, At: at, Retry: true},
			{Text: text, At: at},
		},
		Selected: 0,
		Now:      now,
	}
}

func sampleGoBackSeveral(lang string, now time.Time) GoBackState {
	if lang == "ko" {
		last := "영업시간 표에 일요일 휴무 안내도 같이 넣어 줘"
		return GoBackState{
			Rows: []GoBackRow{
				{Text: last, At: now.Add(-2 * time.Minute), Retry: true},
				{Text: last, At: now.Add(-2 * time.Minute)},
				{Text: "메뉴판 사진 보고 가격표 정리해 줘", At: now.Add(-9 * time.Minute), Images: 2},
				{Text: "우리 동네 작은 서점 소개 페이지 초안을 만들고 모바일 화면에서도 보기 좋게 간격과 글자 크기를 다듬어 줘", At: now.Add(-18 * time.Minute)},
				{Text: "첫 화면 인사말을 조금 더 따뜻하게 바꿔 줘", At: now.Add(-45 * time.Minute)},
			},
			Selected: 0,
			Now:      now,
		}
	}
	last := "Add a Sunday closed note to the opening hours table"
	return GoBackState{
		Rows: []GoBackRow{
			{Text: last, At: now.Add(-2 * time.Minute), Retry: true},
			{Text: last, At: now.Add(-2 * time.Minute)},
			{Text: "Turn these menu photos into a clean price list", At: now.Add(-9 * time.Minute), Images: 2},
			{Text: "Draft a simple page for our neighborhood bookshop and adjust spacing and text size so it reads well on a phone", At: now.Add(-18 * time.Minute)},
			{Text: "Make the welcome note at the top feel a little warmer", At: now.Add(-45 * time.Minute)},
		},
		Selected: 0,
		Now:      now,
	}
}

func sampleGoBackMany(lang string, now time.Time) GoBackState {
	base := sampleGoBackSeveral(lang, now)
	if lang == "ko" {
		extra := []GoBackRow{
			{Text: "오시는 길 아래에 버스 정류장 안내도 넣어 줘", At: now.Add(-75 * time.Minute)},
			{Text: "가게 사진은 밝은 톤으로 맞춰 줘", At: now.Add(-2 * time.Hour), Images: 1},
			{Text: "하단 연락처에 인스타그램 링크를 추가해 줘", At: now.AddDate(0, 0, -1)},
			{Text: "이 폴더에 있는 메모 파일부터 먼저 정리해 줘", At: now.AddDate(0, 0, -2)},
		}
		base.Rows = append(base.Rows, extra...)
	} else {
		extra := []GoBackRow{
			{Text: "Add the nearest bus stop under the directions section", At: now.Add(-75 * time.Minute)},
			{Text: "Keep the shop photos bright and natural", At: now.Add(-2 * time.Hour), Images: 1},
			{Text: "Add our Instagram link beside the contact info", At: now.AddDate(0, 0, -1)},
			{Text: "Start by sorting the loose notes in this folder", At: now.AddDate(0, 0, -2)},
		}
		base.Rows = append(base.Rows, extra...)
	}
	base.Top = 2
	base.Selected = 3
	return base
}

func renderGoBackFrame(f Frame, s GoBackState, lang string) string {
	f.Full = true
	connected := "Connected"
	if lang == "ko" {
		connected = "연결됨"
	}
	header := f.Header("bookshop", connected, false)
	footer := f.GoBackFooter(s, s.Now)
	conv := []string{""}
	if len(s.Rows) > 0 {
		preview := s.Rows[min(1, len(s.Rows)-1)].Text
		conv = append(conv,
			"  "+f.Theme.Dim.Render(fit("› "+preview, max(1, f.Width-2))),
			"  "+f.Theme.Faint.Render("· "+Words(lang).Evidence.Done),
		)
	}
	cardHeight := max(6, f.Height-len(header)-len(conv)-1)
	card, _ := f.GoBackCard(s, cardHeight)
	return f.Join(header, conv, card, []string{footer}, true)
}

func TestGoBackCopyDerived(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 6, 16, 20, 0, 0, time.UTC)

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			g := c.GoBack

			for _, field := range []string{
				g.Title, g.TinyTitle, g.FilesStay, g.FilesStayShort, g.Empty,
				g.RetryTitle, g.RetryBadge, g.EmptyRequest, g.PicturesOnlyRequest,
				c.Time.JustNow, c.Time.MinutesAgo, c.Time.Yesterday,
				g.SendAgainAction, g.EditAction, g.TinyEditAction, g.MoveHint, g.CloseEsc, g.Status,
				g.DoneEdit, g.DoneRetry,
				g.Count[0], g.PicturesCount[0], g.PicturesTextOnly[0], g.MoreAbove[0], g.MoreBelow[0],
			} {
				if field == "" {
					t.Fatalf("empty GoBack label in %q", lang)
				}
				lower := strings.ToLower(field)
				for _, bad := range []string{"엔진", "주인님", "비브", "fork", "포크", "branch", "브랜치"} {
					if strings.Contains(lower, bad) {
						t.Errorf("forbidden term %q in %q label %q", bad, lang, field)
					}
				}
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			s := sampleGoBackSeveral(lang, now)

			retryCard, _ := f.GoBackCard(s, 16)
			retryText := ansi.Strip(strings.Join(retryCard, "\n"))
			for _, want := range []string{
				g.Title, g.FilesStay, g.RetryTitle, g.RetryBadge,
				formatCount(g.PicturesTextOnly, 2), g.SendAgainAction, g.CloseEsc,
			} {
				if !strings.Contains(retryText, want) {
					t.Errorf("retry card missing %q:\n%s", want, retryText)
				}
			}

			sEdit := s
			sEdit.Selected = 2
			editCard, _ := f.GoBackCard(sEdit, 16)
			editText := ansi.Strip(strings.Join(editCard, "\n"))
			if !strings.Contains(editText, g.EditAction) {
				t.Errorf("edit card missing %q:\n%s", g.EditAction, editText)
			}

			emptyCard, _ := f.GoBackCard(GoBackState{Now: now}, 12)
			emptyText := ansi.Strip(strings.Join(emptyCard, "\n"))
			if !strings.Contains(emptyText, g.FilesStay) || !strings.Contains(emptyText, g.Empty) {
				t.Errorf("empty card missing expected copy:\n%s", emptyText)
			}

			for _, retry := range []bool{false, true} {
				noteLines := f.GoBackNotice(retry)
				noteText := ansi.Strip(strings.Join(noteLines, "\n"))
				want := g.DoneEdit
				if retry {
					want = g.DoneRetry
				}
				flatNote := strings.Join(strings.Fields(strings.ReplaceAll(noteText, "·", " ")), " ")
				flatWant := strings.Join(strings.Fields(strings.ReplaceAll(want, "·", " ")), " ")
				if !strings.Contains(flatNote, flatWant) {
					t.Errorf("GoBackNotice(%v) = %q, want %q", retry, noteText, want)
				}
				if strings.Contains(noteText, "?") {
					t.Errorf("GoBackNotice(%v) must be a note, not a question: %q", retry, noteText)
				}
			}

			big := make([]GoBackRow, 512)
			big[0] = GoBackRow{Text: "Latest request", At: now, Retry: true}
			for i := 1; i < len(big); i++ {
				big[i] = GoBackRow{Text: fmt.Sprintf("Request %d", i), At: now.Add(-time.Duration(i) * time.Minute)}
			}
			for _, tc := range [][2]int{{0, 0}, {200, 202}, {0, 400}, {500, 511}} {
				st := GoBackState{Rows: big, Top: tc[0], Selected: tc[1], Now: now}
				blocks, top, end := layoutGoBackWindow(f, st, 10, 72)
				if tc[1] < top || tc[1] >= end {
					t.Errorf("big list top=%d sel=%d outside [%d,%d)", tc[0], tc[1], top, end)
				}
				if len(blocks) > 16 {
					t.Errorf("big list top=%d sel=%d rendered %d rows, expected O(visible)", tc[0], tc[1], len(blocks))
				}
				vTop, vCount := f.GoBackVisible(st, 16)
				if vCount <= 0 || tc[1] < vTop || tc[1] >= vTop+vCount {
					t.Errorf("GoBackVisible top=%d sel=%d outside [%d,%d)", tc[0], tc[1], vTop, vTop+vCount)
				}
			}

			active := f
			active.ControlActive = true
			for _, sel := range []int{0, 1} {
				st := s
				st.Selected = sel
				cardRows, _ := active.GoBackCard(st, 16)
				if got := ansi.Strip(strings.Join(cardRows, "\n")); !strings.Contains(got, c.StopControl) {
					t.Errorf("active card sel=%d missing %q:\n%s", sel, c.StopControl, got)
				}
				if got := ansi.Strip(active.GoBackFooter(st, now)); !strings.Contains(got, c.StopControl) {
					t.Errorf("active footer sel=%d missing %q: %q", sel, c.StopControl, got)
				}
				tiny := active
				tiny.Layout = Measure(52, 12)
				tinyRows, _ := tiny.GoBackCard(st, 2)
				if len(tinyRows) != 2 {
					t.Fatalf("tiny sel=%d got %d rows, want 2", sel, len(tinyRows))
				}
				for _, r := range tinyRows {
					if ansi.StringWidth(r) > 52 {
						t.Errorf("tiny sel=%d overflow: %q", sel, r)
					}
				}
				if got := ansi.Strip(strings.Join(tinyRows, "\n")); !strings.Contains(got, c.StopControl) {
					t.Errorf("tiny active sel=%d missing %q:\n%s", sel, c.StopControl, got)
				}
			}
		})
	}
}

func TestGoBackGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	now := time.Date(2026, 12, 6, 16, 20, 0, 0, time.UTC)

	type scene struct {
		name  string
		state func(lang string) GoBackState
		sizes [][2]int
	}
	scenes := []scene{
		{
			name:  "one",
			state: func(lang string) GoBackState { return sampleGoBackOne(lang, now) },
			sizes: [][2]int{{80, 24}},
		},
		{
			name:  "several",
			state: func(lang string) GoBackState { return sampleGoBackSeveral(lang, now) },
			sizes: [][2]int{{64, 24}, {80, 24}, {120, 36}},
		},
		{
			name: "long",
			state: func(lang string) GoBackState {
				s := sampleGoBackSeveral(lang, now)
				s.Selected = 3
				return s
			},
			sizes: [][2]int{{64, 24}, {80, 24}},
		},
		{
			name:  "scrolled",
			state: func(lang string) GoBackState { return sampleGoBackMany(lang, now) },
			sizes: [][2]int{{64, 24}, {80, 24}},
		},
	}

	for _, lang := range []string{"ko", "en"} {
		for _, sc := range scenes {
			for _, sz := range sc.sizes {
				w, h := sz[0], sz[1]
				name := fmt.Sprintf("goback-%s-%s-%dx%d", sc.name, lang, w, h)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, h), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					frame := ansi.Strip(renderGoBackFrame(f, sc.state(lang), lang))
					rows := strings.Split(frame, "\n")
					if len(rows) != h {
						t.Fatalf("got %d rows, want %d", len(rows), h)
					}
					for i, row := range rows {
						if n := ansi.StringWidth(row); n > w {
							t.Errorf("row %d exceeds %d cells (%d): %q", i+1, w, n, row)
						}
					}
					checkPartsGolden(t, name, frame)
				})
			}
		}

		t.Run("goback-tiny-"+lang, func(t *testing.T) {
			f := Frame{Layout: Measure(52, 12), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
			sRetry := sampleGoBackSeveral(lang, now)
			sEdit := sRetry
			sEdit.Selected = 2
			r1, _ := f.GoBackCard(sRetry, 2)
			r2, _ := f.GoBackCard(sEdit, 2)
			out := ansi.Strip(strings.Join(append(append(r1, ""), r2...), "\n"))
			for i, row := range strings.Split(out, "\n") {
				if n := ansi.StringWidth(row); n > 52 {
					t.Errorf("tiny row %d exceeds 52 cells (%d): %q", i+1, n, row)
				}
				if strings.HasSuffix(row, " ") {
					t.Errorf("tiny row %d has trailing space: %q", i+1, row)
				}
			}
			checkPartsGolden(t, "goback-tiny-"+lang+"-52x12", out)
		})

		for _, w := range []int{64, 80, 120} {
			name := fmt.Sprintf("goback-notice-%s-%d", lang, w)
			t.Run(name, func(t *testing.T) {
				f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				lines := append([]string{}, f.GoBackNotice(false)...)
				lines = append(lines, "")
				lines = append(lines, f.GoBackNotice(true)...)
				out := ansi.Strip(strings.Join(lines, "\n"))
				for i, row := range strings.Split(out, "\n") {
					if n := ansi.StringWidth(row); n > w {
						t.Errorf("notice row %d exceeds %d cells (%d): %q", i+1, w, n, row)
					}
					if strings.HasSuffix(row, " ") {
						t.Errorf("notice row %d has trailing space: %q", i+1, row)
					}
				}
				checkPartsGolden(t, name, out)
			})
		}
	}
}

func TestGoBackStyledGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "")
	now := time.Date(2026, 12, 6, 16, 20, 0, 0, time.UTC)

	cases := []struct {
		name  string
		lang  string
		state func(lang string) GoBackState
	}{
		{
			name:  "several",
			lang:  "ko",
			state: func(lang string) GoBackState { return sampleGoBackSeveral(lang, now) },
		},
		{
			name:  "several",
			lang:  "en",
			state: func(lang string) GoBackState { return sampleGoBackSeveral(lang, now) },
		},
		{
			name: "long",
			lang: "ko",
			state: func(lang string) GoBackState {
				s := sampleGoBackSeveral(lang, now)
				s.Selected = 3
				return s
			},
		},
	}

	for _, tc := range cases {
		for _, mode := range []struct {
			name string
			dark bool
		}{{"dark", true}, {"light", false}} {
			gname := fmt.Sprintf("goback-styled-%s-%s-%s-80x24", tc.name, mode.name, tc.lang)
			t.Run(gname, func(t *testing.T) {
				t.Setenv("BIV_THEME", mode.name)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, mode.dark)}
				frame := renderGoBackFrame(f, tc.state(tc.lang), tc.lang)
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
