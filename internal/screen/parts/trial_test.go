package parts

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

var trialStates = []TrialState{TrialMaking, TrialReady, TrialOpened}

func trialSampleWays(lang string) (short [3]string, long string) {
	if lang == "ko" {
		return [3]string{"한 화면에 모두 보기", "카드로 나눠 보기", "표로 정리해 보기"},
			"신간과 추천 도서를 계절별 서가 묶음으로 나눠 한 화면에서 제목과 저자로 바로 찾아보는 책 목록"
	}
	return [3]string{"Everything on one page", "Split into cards", "Laid out as a table"},
		"Seasonal shelves with new arrivals and staff picks on one page, searchable by title or author"
}

func trialFrame(lang string, w, h int) Frame {
	return Frame{Layout: Measure(w, h), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
}

func trialLineRows(f Frame, lang string) []string {
	short, long := trialSampleWays(lang)
	rows := []string{
		TrialLine(f, Trial{Way: short[0], State: TrialOpened}),
		TrialLine(f, Trial{Way: short[1], State: TrialReady}),
		TrialLine(f, Trial{Way: short[2], State: TrialMaking}),
	}
	for _, way := range []string{long, ""} {
		rows = append(rows, "")
		for _, state := range trialStates {
			rows = append(rows, TrialLine(f, Trial{Way: way, State: state}))
		}
	}
	return rows
}

func trialPickRows(f Frame, lang string) []string {
	short, long := trialSampleWays(lang)
	return []string{
		TrialPickLine(f, TrialPick{Kept: short[1], PutAway: 2}),
		TrialPickLine(f, TrialPick{Kept: short[1], PutAway: 1}),
		TrialPickLine(f, TrialPick{Kept: short[1]}),
		"",
		TrialPickLine(f, TrialPick{Kept: long, PutAway: 2}),
	}
}

func TestTrialLabelsWordedInBothLanguages(t *testing.T) {
	for _, lang := range []string{"ko", "en"} {
		tl := Words(lang).Trial
		for _, label := range []string{tl.Making, tl.Ready, tl.Opened, tl.Kept, tl.PutAway[0]} {
			if strings.TrimSpace(label) == "" {
				t.Fatalf("empty Trial label in %q", lang)
			}
			for _, bad := range []string{"엔진", "engine", "에이전트", "agent", "주인님", "비브", "시험본", "니다"} {
				if strings.Contains(strings.ToLower(label), bad) {
					t.Errorf("forbidden term %q in %q label %q", bad, lang, label)
				}
			}
		}
	}
}

func TestTrialLineStates(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			tl := Words(lang).Trial
			short, long := trialSampleWays(lang)
			line := func(f Frame, way string, state TrialState) string {
				return ansi.Strip(TrialLine(f, Trial{Way: way, State: state}))
			}
			f80 := trialFrame(lang, 80, 24)

			if got := TrialLine(f80, Trial{Way: short[0], State: "unknown"}); got != "" {
				t.Errorf("unknown state = %q, want empty", got)
			}

			making, ready, opened := line(f80, short[0], TrialMaking), line(f80, short[0], TrialReady), line(f80, short[0], TrialOpened)
			if tl.Making == tl.Ready || !strings.Contains(making, tl.Making) || !strings.Contains(ready, tl.Ready) {
				t.Errorf("making %q and ready %q must carry distinct state words", making, ready)
			}
			if want := ready + " · " + tl.Opened; opened != want {
				t.Errorf("opened = %q, want the ready line plus the opened mark %q", opened, want)
			}

			nameColumn := func(row string) int {
				before, _, found := strings.Cut(row, short[0])
				if !found {
					t.Fatalf("row %q lost the way name %q", row, short[0])
				}
				return ansi.StringWidth(before)
			}
			if a, b := nameColumn(making), nameColumn(ready); a != b {
				t.Errorf("names start at cells %d and %d, want one column", a, b)
			}

			stateOnly := strings.TrimRight(strings.TrimSuffix(ready, short[0]), " ")
			if got := line(f80, "", TrialReady); got != stateOnly {
				t.Errorf("nameless ready = %q, want the state alone %q", got, stateOnly)
			}
			if got, want := line(f80, " \n\t", TrialOpened), stateOnly+" · "+tl.Opened; got != want {
				t.Errorf("nameless opened = %q, want %q", got, want)
			}

			for _, width := range []int{64, 80} {
				f := trialFrame(lang, width, 24)
				for _, state := range trialStates {
					row := line(f, long, state)
					if n := ansi.StringWidth(row); n > width {
						t.Errorf("%dx24 %s row exceeds %d cells (%d): %q", width, state, width, n, row)
					}
					if !strings.Contains(row, "…") || strings.Contains(row, long) {
						t.Errorf("%dx24 %s long name not trimmed: %q", width, state, row)
					}
				}
				if row := line(f, long, TrialMaking); !strings.Contains(row, tl.Making) {
					t.Errorf("%dx24 long making row lost its state mark: %q", width, row)
				}
				if row := line(f, long, TrialOpened); !strings.Contains(row, tl.Ready) || !strings.HasSuffix(row, tl.Opened) {
					t.Errorf("%dx24 long opened row lost a mark: %q", width, row)
				}
			}

			for _, width := range []int{52, 30} {
				f := trialFrame(lang, width, 12)
				for _, state := range trialStates {
					row := line(f, long, state)
					if strings.HasPrefix(row, " ") || ansi.StringWidth(row) > width {
						t.Errorf("tiny %d %s row = %q (width %d), want no indent and no overflow", width, state, row, ansi.StringWidth(row))
					}
				}
			}
		})
	}
}

func TestTrialPickLineReceipt(t *testing.T) {
	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			tl := Words(lang).Trial
			short, long := trialSampleWays(lang)
			pick := func(f Frame, kept string, putAway int) string {
				return ansi.Strip(TrialPickLine(f, TrialPick{Kept: kept, PutAway: putAway}))
			}
			f80 := trialFrame(lang, 80, 24)

			for _, blank := range []string{"", " \n\t"} {
				if got := TrialPickLine(f80, TrialPick{Kept: blank, PutAway: 2}); got != "" {
					t.Errorf("receipt without a kept way = %q, want empty", got)
				}
			}

			kept := "  · " + fmt.Sprintf(tl.Kept, short[1])
			if got := pick(f80, short[1], 0); got != kept {
				t.Errorf("nothing put away = %q, want the kept way alone %q", got, kept)
			}
			several := tl.PutAway[1]
			if several == "" {
				several = tl.PutAway[0]
			}
			for _, tc := range []struct {
				putAway int
				format  string
			}{{1, tl.PutAway[0]}, {2, several}, {3, several}} {
				want := kept + " · " + fmt.Sprintf(tc.format, tc.putAway)
				if got := pick(f80, short[1], tc.putAway); got != want {
					t.Errorf("%d put away = %q, want %q", tc.putAway, got, want)
				}
			}

			count := fmt.Sprintf(several, 2)
			for _, size := range [][2]int{{64, 24}, {80, 24}, {52, 12}} {
				row := pick(trialFrame(lang, size[0], size[1]), long, 2)
				if n := ansi.StringWidth(row); n > size[0] {
					t.Errorf("%dx%d receipt exceeds %d cells (%d): %q", size[0], size[1], size[0], n, row)
				}
				if !strings.Contains(row, "…") || strings.Contains(row, long) || !strings.HasSuffix(row, count) {
					t.Errorf("%dx%d receipt = %q, want the name trimmed and the count %q whole", size[0], size[1], row, count)
				}
			}
		})
	}
}

func TestTrialTextSameOnEveryColorProfile(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "")

	render := func(lang string, profile colorprofile.Profile, dark bool) string {
		f := Frame{Layout: Measure(80, 24), Copy: Words(lang), Theme: theme.Resolve(profile, dark)}
		return strings.Join(slices.Concat(trialLineRows(f, lang), trialPickRows(f, lang)), "\n")
	}
	for _, lang := range []string{"ko", "en"} {
		plain := render(lang, colorprofile.ASCII, true)
		for _, prof := range []struct {
			name    string
			profile colorprofile.Profile
			dark    bool
		}{
			{"ansi-dark", colorprofile.ANSI, true},
			{"ansi256-dark", colorprofile.ANSI256, true},
			{"truecolor-dark", colorprofile.TrueColor, true},
			{"truecolor-light", colorprofile.TrueColor, false},
		} {
			colored := render(lang, prof.profile, prof.dark)
			if colored == plain {
				t.Fatalf("%s %s rendered without color, so the comparison proves nothing", lang, prof.name)
			}
			if got, want := ansi.Strip(colored), ansi.Strip(plain); got != want {
				t.Errorf("%s %s text differs from the no-color text:\ngot:\n%s\nwant:\n%s", lang, prof.name, got, want)
			}
		}
	}
}
