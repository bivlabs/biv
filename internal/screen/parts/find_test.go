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

func makeFindMatch(who, text, needle string, at time.Time) FindMatch {
	start := strings.Index(strings.ToLower(text), strings.ToLower(needle))
	end := 0
	if start >= 0 {
		end = start + len(needle)
	}
	return FindMatch{Who: who, Text: text, Start: start, End: end, At: at}
}

func sampleFindMatches(lang string, now time.Time) (query string, matches []FindMatch) {
	if lang == "ko" {
		q := "영업시간"
		return q, []FindMatch{
			makeFindMatch("you", "우리 동네 작은 서점 소개 페이지를 만들고 영업시간과 오시는 길을 넣어 줘", q, now.Add(-42*time.Minute)),
			makeFindMatch("step", "index.html에 영업시간 표와 지도 링크를 추가하고 브라우저에서 확인했어요", q, now.Add(-38*time.Minute)),
			makeFindMatch("biv", "서점 안내 페이지에 화–토 영업시간(10:00~19:00)과 오시는 길을 넣었어요.", q, now.Add(-35*time.Minute)),
			makeFindMatch("you", "첫 화면 상단 소개 문구는 조금 더 따뜻하게 다듬고 모바일에서 여백을 넉넉히 잡은 뒤 아래쪽 영업시간 표에 일요일 휴무 안내도 꼭 같이 넣어 줘", q, now.Add(-12*time.Minute)),
		}
	}
	q := "hours"
	return q, []FindMatch{
		makeFindMatch("you", "Build a simple page for our neighborhood bookshop with opening hours and directions", q, now.Add(-42*time.Minute)),
		makeFindMatch("step", "Updated index.html with the opening hours table and checked the mobile screen", q, now.Add(-38*time.Minute)),
		makeFindMatch("biv", "Added the Tuesday–Saturday opening hours (10:00–19:00) and map link to the page.", q, now.Add(-35*time.Minute)),
		makeFindMatch("you", "Make the welcome intro at the top feel warmer, keep generous spacing on a phone screen, and add a Sunday closed line right under the opening hours table", q, now.Add(-12*time.Minute)),
	}
}

func sampleManyFindMatches(lang string, now time.Time) (string, []FindMatch) {
	q, base := sampleFindMatches(lang, now)
	if lang == "ko" {
		extra := []FindMatch{
			makeFindMatch("biv", "영업시간 표 하단에 공휴일 휴무 안내 문구도 함께 추가했어요.", q, now.Add(-10*time.Minute)),
			makeFindMatch("step", "모바일 화면(390px)에서 영업시간 표 줄바꿈이 깨지지 않는지 다시 확인했어요", q, now.Add(-8*time.Minute)),
			makeFindMatch("you", "영업시간 글자를 조금 더 진하게 보여 줘", q, now.Add(-5*time.Minute)),
			makeFindMatch("biv", "영업시간 제목과 시간 숫자의 대비를 높여 한눈에 보이도록 바꿨어요.", q, now.Add(-3*time.Minute)),
			makeFindMatch("step", "수정된 페이지의 영업시간 구역을 다시 확인했어요 · 오류 없음", q, now.Add(-2*time.Minute)),
		}
		return q, append(base, extra...)
	}
	extra := []FindMatch{
		makeFindMatch("biv", "Added a holiday schedule note directly below the opening hours table.", q, now.Add(-10*time.Minute)),
		makeFindMatch("step", "Rechecked the opening hours table on a 390px mobile viewport — no wrapping glitches", q, now.Add(-8*time.Minute)),
		makeFindMatch("you", "Make the opening hours text slightly bolder so it stands out", q, now.Add(-5*time.Minute)),
		makeFindMatch("biv", "Increased contrast on the opening hours heading and time figures.", q, now.Add(-3*time.Minute)),
		makeFindMatch("step", "Verified the updated opening hours section in browser · no errors", q, now.Add(-2*time.Minute)),
	}
	return q, append(base, extra...)
}

func TestFindCopyDerived(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 6, 16, 40, 0, 0, time.UTC)

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			fl := c.Find

			for _, field := range []string{
				fl.Title, fl.QueryLabel, fl.Placeholder,
				fl.CountPosition, fl.NoMatchesShort,
				fl.EmptyHint, fl.NoMatches,
				fl.WhoYou, fl.WhoBiv, fl.WhoStep, fl.WhoOther,
				c.Time.JustNow, c.Time.MinutesAgo, c.Time.Yesterday,
				fl.MoreAbove[0], fl.MoreBelow[0],
				fl.MoveHint, fl.OpenHint, fl.BackEsc, fl.Status,
			} {
				if field == "" {
					t.Fatalf("empty Find label in %q", lang)
				}
				lower := strings.ToLower(field)
				for _, bad := range []string{"엔진", "주인님", "비브", "regex", "정규식"} {
					if strings.Contains(lower, bad) {
						t.Errorf("forbidden term %q in %q label %q", bad, lang, field)
					}
				}
			}

			if fl.WhoYou == fl.WhoBiv || fl.WhoYou == fl.WhoStep || fl.WhoBiv == fl.WhoStep {
				t.Errorf("Who text marks must be distinct in %q", lang)
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			q, matches := sampleFindMatches(lang, now)

			emptyFrame := ansi.Strip(FindFrame(f, "bookshop", false, FindState{Now: now}, ""))
			emptyFlat := strings.Join(strings.Fields(emptyFrame), " ")
			if !strings.Contains(emptyFlat, fl.EmptyHint) || !strings.Contains(emptyFrame, fl.Placeholder) {
				t.Errorf("empty find frame missing expected copy:\n%s", emptyFrame)
			}

			missing := "없는단어"
			if lang == "en" {
				missing = "parking"
			}
			noMatch := ansi.Strip(FindFrame(f, "bookshop", false, FindState{Query: missing, Caret: len(missing), Now: now}, ""))
			noMatchFlat := strings.Join(strings.Fields(noMatch), " ")
			if !strings.Contains(noMatchFlat, fmt.Sprintf(fl.NoMatches, missing)) || !strings.Contains(noMatch, fl.NoMatchesShort) {
				t.Errorf("no-match frame missing expected copy:\n%s", noMatch)
			}

			mixed := ansi.Strip(FindFrame(f, "bookshop", false, FindState{Query: q, Caret: len(q), Matches: matches, Selected: 1, Now: now}, ""))
			for _, want := range []string{
				fl.Title, fl.WhoYou, fl.WhoBiv, fl.WhoStep,
				fmt.Sprintf(fl.CountPosition, 2, len(matches)),
				"[" + q + "]", fl.OpenHint, fl.BackEsc,
			} {
				if !strings.Contains(mixed, want) {
					t.Errorf("mixed find frame missing %q:\n%s", want, mixed)
				}
			}

			narrow := f
			narrow.Layout = Measure(64, 24)
			longMatch := matches[3]
			longFrame := ansi.Strip(FindFrame(narrow, "bookshop", false, FindState{
				Query: q, Caret: len(q), Matches: []FindMatch{longMatch}, Selected: 0, Now: now,
			}, ""))
			if !strings.Contains(longFrame, "["+q+"]") {
				t.Errorf("long line cut dropped match %q at 64 cols:\n%s", q, longFrame)
			}

			big := make([]FindMatch, 512)
			for i := range big {
				big[i] = makeFindMatch("biv", fmt.Sprintf("Result %d mentions %s cleanly", i+1, q), q, now)
			}
			for _, tc := range [][2]int{{0, 0}, {200, 202}, {0, 400}, {500, 511}} {
				st := FindState{Query: q, Caret: len(q), Matches: big, Top: tc[0], Selected: tc[1], Now: now}
				blocks, top, end := layoutFindWindow(f, st, 18)
				if tc[1] < top || tc[1] >= end {
					t.Errorf("big find top=%d sel=%d outside [%d,%d)", tc[0], tc[1], top, end)
				}
				if len(blocks) > 24 {
					t.Errorf("big find top=%d sel=%d rendered %d rows, expected O(visible)", tc[0], tc[1], len(blocks))
				}
				vTop, vCount := FindVisible(f, st, "")
				if vCount <= 0 || tc[1] < vTop || tc[1] >= vTop+vCount {
					t.Errorf("FindVisible top=%d sel=%d outside [%d,%d)", tc[0], tc[1], vTop, vTop+vCount)
				}
			}

			cx, cy := FindQueryCursor(f, FindState{Query: q, Caret: len(q), Now: now})
			if cy != 1 || cx <= 0 || cx >= f.Width {
				t.Errorf("unexpected FindQueryCursor = (%d, %d)", cx, cy)
			}

			active := f
			active.ControlActive = true
			for _, st := range []FindState{{Now: now}, {Query: q, Caret: len(q), Matches: matches, Now: now}} {
				if foot := ansi.Strip(FindFooter(active, st)); !strings.Contains(foot, c.StopControl) {
					t.Errorf("active control footer missing %q: %q", c.StopControl, foot)
				}
			}

			for _, sz := range [][2]int{{52, 12}, {80, 10}, {24, 8}} {
				tiny := f
				tiny.Layout = Measure(sz[0], sz[1])
				got := FindFrame(tiny, "bookshop", false, FindState{Query: q, Caret: len(q), Matches: matches, Now: now}, "")
				if got != tiny.TinyNotice() || ansi.StringWidth(got) > sz[0] {
					t.Errorf("Tiny %dx%d got %q, want TinyNotice %q", sz[0], sz[1], got, tiny.TinyNotice())
				}
			}
		})
	}
}

func TestFindGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	now := time.Date(2026, 12, 6, 16, 40, 0, 0, time.UTC)

	type scene struct {
		name  string
		state func(lang string) FindState
		sizes [][2]int
	}
	scenes := []scene{
		{
			name:  "empty",
			state: func(string) FindState { return FindState{Now: now} },
			sizes: [][2]int{{80, 24}},
		},
		{
			name: "no-match",
			state: func(lang string) FindState {
				q := "parking"
				if lang == "ko" {
					q = "주차장"
				}
				return FindState{Query: q, Caret: len(q), Now: now}
			},
			sizes: [][2]int{{80, 24}},
		},
		{
			name: "matches",
			state: func(lang string) FindState {
				q, ms := sampleFindMatches(lang, now)
				return FindState{Query: q, Caret: len(q), Matches: ms, Selected: 1, Now: now}
			},
			sizes: [][2]int{{64, 24}, {80, 24}, {120, 36}},
		},
		{
			name: "long-line",
			state: func(lang string) FindState {
				q, ms := sampleFindMatches(lang, now)
				return FindState{Query: q, Caret: len(q), Matches: ms, Selected: 3, Now: now}
			},
			sizes: [][2]int{{64, 24}, {80, 24}},
		},
		{
			name: "scrolled",
			state: func(lang string) FindState {
				q, ms := sampleManyFindMatches(lang, now)
				return FindState{Query: q, Caret: len(q), Matches: ms, Selected: 3, Top: 2, Now: now}
			},
			sizes: [][2]int{{64, 24}, {80, 24}},
		},
	}

	for _, lang := range []string{"ko", "en"} {
		for _, sc := range scenes {
			for _, sz := range sc.sizes {
				w, h := sz[0], sz[1]
				name := fmt.Sprintf("find-%s-%s-%dx%d", sc.name, lang, w, h)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, h), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					frame := ansi.Strip(FindFrame(f, "bookshop", false, sc.state(lang), ""))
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

		t.Run("find-tiny-"+lang, func(t *testing.T) {
			f := Frame{Layout: Measure(52, 12), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
			q, ms := sampleFindMatches(lang, now)
			out := ansi.Strip(FindFrame(f, "bookshop", false, FindState{Query: q, Caret: len(q), Matches: ms, Now: now}, ""))
			if ansi.StringWidth(out) > 52 {
				t.Errorf("tiny overflow: %q", out)
			}
			checkPartsGolden(t, "find-tiny-"+lang+"-52x12", out)
		})
	}
}

func TestFindStyledGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "")
	now := time.Date(2026, 12, 6, 16, 40, 0, 0, time.UTC)

	cases := []struct {
		name     string
		lang     string
		selected int
	}{
		{"matches", "ko", 1},
		{"matches", "en", 1},
		{"long-line", "ko", 3},
	}

	for _, tc := range cases {
		for _, mode := range []struct {
			name string
			dark bool
		}{{"dark", true}, {"light", false}} {
			gname := fmt.Sprintf("find-styled-%s-%s-%s-80x24", tc.name, mode.name, tc.lang)
			t.Run(gname, func(t *testing.T) {
				t.Setenv("BIV_THEME", mode.name)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, mode.dark)}
				q, ms := sampleFindMatches(tc.lang, now)
				frame := FindFrame(f, "bookshop", false, FindState{Query: q, Caret: len(q), Matches: ms, Selected: tc.selected, Now: now}, "")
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
