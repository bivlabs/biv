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

func sampleNextItems(lang string) []string {
	if lang == "ko" {
		return []string{
			"메뉴판 사진 보고 가격표 정리해 줘\n세부 항목은 다음 줄에",
			"하단 연락처에 인스타그램 링크를 추가해 줘",
			"우리 동네 작은 서점 소개 페이지의 영업시간 표와 오시는 길 지도 안내를 모바일 화면에서도 읽기 편하게 다듬어 줘",
			"가게 사진은 밝고 자연스러운 톤으로 맞춰 줘",
			"주말 휴무 안내 문구도 상단에 짧게 넣어 줘",
		}
	}
	return []string{
		"Turn these menu photos into a clean price list\nsecond line details",
		"Add our Instagram link beside the contact info",
		"Polish the neighborhood bookshop opening hours table and map directions so everything reads clearly on a phone screen",
		"Keep the shop photos bright and natural",
		"Add a short weekend closing note near the top",
	}
}

func renderNextDock(f Frame, s NextState, working bool, typed string, now time.Time) string {
	f.Full = true
	t := f.Theme
	var out []string
	out = append(out, NextRows(f, s)...)
	if f.Size != Tiny {
		w := f.Width - 4
		inner := w - 4
		border, prompt, inlineHint := t.Accent, f.Copy.Prompt, t.Pill(f.Copy.SendHint, false)
		if working {
			border, prompt, inlineHint = t.Border, f.Copy.Footer.Steer, t.Dim.Inherit(t.Band).Render(f.EscHint("Esc "+f.Copy.Footer.Stop))
		}
		text := t.Faint.Inherit(t.Band).Render(prompt)
		if typed != "" {
			text = t.Ink.Inherit(t.Band).Render(fit(typed, max(1, inner-2)))
		}
		line := t.Accent.Bold(true).Inherit(t.Band).Render("› ") + text
		if gap := inner - ansi.StringWidth(line+inlineHint); typed == "" && gap > 0 {
			line += t.Band.Render(strings.Repeat(" ", gap)) + inlineHint
		}
		out = append(out, Box(w, "", border, t.Band, []string{line})...)
	}
	if hint := NextHint(f, working, typed != "", len(s.Items) > 0); hint != "" {
		out = append(out, hint)
	}
	return strings.Join(out, "\n")
}

func TestNextCopyDerived(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			n := c.Next

			for _, field := range []string{
				n.NextUp, n.WaitingTag, n.Untitled,
				n.MoreSaved[0], n.WaitingFailed[0], n.WaitingStopped[0],
				n.WaitingNeedsAnswer[0], n.WaitingDefault[0],
				n.HintKeyEnter, n.HintTellNow, n.HintKeyTab, n.HintSaveNext, n.HintEditLast,
				n.TinyHintNow, n.TinyHintNext, n.TinyHintEditLast,
				n.TinyNextOne, n.TinyNextMany, n.TinyWaiting[0],
				n.Started, n.Restored[0],
			} {
				if field == "" {
					t.Fatalf("empty Next label in %q", lang)
				}
				if strings.Contains(field, "엔진") || strings.Contains(field, "주인님") || strings.Contains(field, "비브") {
					t.Errorf("forbidden term in %q label %q", lang, field)
				}
			}

			f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			items := sampleNextItems(lang)

			if got := NextRows(f, NextState{}); len(got) != 0 {
				t.Errorf("empty NextRows = %q, want nil", got)
			}
			if got := NextHint(f, false, false, false); got != "" {
				t.Errorf("idle empty NextHint = %q, want empty", got)
			}
			if got := NextHint(f, true, false, false); got != "" {
				t.Errorf("working empty no-saved NextHint = %q, want empty", got)
			}
			if got := NextWaitingLine(f, "", 2); got != "" {
				t.Errorf("empty reason NextWaitingLine = %q, want empty", got)
			}
			if got := NextDraftRestoredLine(f, 0); got != "" {
				t.Errorf("zero NextDraftRestoredLine = %q, want empty", got)
			}

			five := NextRows(f, NextState{Items: items})
			if len(five) != 4 {
				t.Fatalf("five items got %d rows, want 4:\n%s", len(five), strings.Join(five, "\n"))
			}
			fiveText := ansi.Strip(strings.Join(five, "\n"))
			if !strings.Contains(fiveText, n.NextUp) || !strings.Contains(fiveText, formatCount(n.MoreSaved, 2)) {
				t.Errorf("five items missing NextUp or MoreSaved:\n%s", fiveText)
			}
			if strings.Contains(fiveText, "second line") || strings.Contains(fiveText, "세부 항목") {
				t.Errorf("NextRows leaked second line of multi-line request:\n%s", fiveText)
			}

			for _, reason := range []string{"failed", "stopped", "needs_answer", "other"} {
				rows := NextRows(f, NextState{Items: items[:2], Waiting: reason})
				txt := ansi.Strip(strings.Join(rows, "\n"))
				want := n.WaitingMessage(reason, 2)
				if !strings.Contains(txt, want) || !strings.Contains(txt, n.WaitingTag) {
					t.Errorf("waiting %q missing %q or %q:\n%s", reason, want, n.WaitingTag, txt)
				}
				if strings.Contains(txt, "?") || strings.Contains(txt, "needs_answer") {
					t.Errorf("waiting %q leaked raw token or question:\n%s", reason, txt)
				}
			}

			wt := ansi.Strip(NextHint(f, true, true, false))
			if !strings.Contains(wt, n.HintTellNow) || !strings.Contains(wt, n.HintSaveNext) {
				t.Errorf("working+text hint mismatch: %q", wt)
			}
			es := ansi.Strip(NextHint(f, true, false, true))
			if !strings.Contains(es, n.HintEditLast) {
				t.Errorf("empty+saved hint mismatch: %q", es)
			}

			if got := ansi.Strip(NextStartedLine(f)); !strings.Contains(got, n.Started) || strings.Contains(got, "?") {
				t.Errorf("NextStartedLine mismatch: %q", got)
			}
			for _, count := range []int{1, 3} {
				got := ansi.Strip(NextDraftRestoredLine(f, count))
				if !strings.Contains(got, formatCount(n.Restored, count)) || strings.Contains(got, "?") || strings.Contains(got, "EXTRA") {
					t.Errorf("NextDraftRestoredLine(%d) mismatch: %q", count, got)
				}
			}

			tiny := f
			tiny.Layout = Measure(48, 12)
			for _, st := range []NextState{{Items: items[:1]}, {Items: items[:3]}, {Items: items[:2], Waiting: "failed"}} {
				rows := NextRows(tiny, st)
				if len(rows) != 1 || ansi.StringWidth(rows[0]) > 48 {
					t.Errorf("tiny NextRows(%+v) = %q", st, rows)
				}
			}
			for _, hint := range []string{NextHint(tiny, true, true, false), NextHint(tiny, true, false, true)} {
				if hint == "" || ansi.StringWidth(hint) > 48 {
					t.Errorf("tiny NextHint overflow or empty: %q", hint)
				}
			}
		})
	}
}

func TestNextGoldens(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	now := time.Date(2026, 12, 6, 16, 35, 0, 0, time.UTC)

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			items := sampleNextItems(lang)
			typed := "Also keep the font size readable on phones"
			if lang == "ko" {
				typed = "모바일에서도 글자 크기를 조금 더 키워 줘"
			}

			for _, w := range []int{64, 80, 120} {
				name := fmt.Sprintf("next-saved-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					var sections []string
					sections = append(sections, renderNextDock(f, NextState{Items: items[:1]}, true, "", now))
					sections = append(sections, renderNextDock(f, NextState{Items: items[:3]}, true, typed, now))
					sections = append(sections, renderNextDock(f, NextState{Items: items}, true, "", now))
					sections = append(sections, renderNextDock(f, NextState{}, false, "", now))
					out := ansi.Strip(strings.Join(sections, "\n\n"))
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

			for _, w := range []int{64, 80} {
				name := fmt.Sprintf("next-states-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					var blocks []string
					for _, reason := range []string{"failed", "stopped", "needs_answer"} {
						blocks = append(blocks, strings.Join(NextRows(f, NextState{Items: items[:2], Waiting: reason}), "\n"))
					}
					blocks = append(blocks, strings.Join([]string{
						NextStartedLine(f),
						NextDraftRestoredLine(f, 1),
						NextDraftRestoredLine(f, 3),
					}, "\n"))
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

			t.Run("next-tiny-"+lang, func(t *testing.T) {
				f := Frame{Layout: Measure(48, 12), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
				lines := []string{
					NextRows(f, NextState{Items: items[:1]})[0],
					NextRows(f, NextState{Items: items[:3]})[0],
					NextRows(f, NextState{Items: items[:2], Waiting: "failed"})[0],
					NextHint(f, true, true, false),
					NextHint(f, true, false, true),
					NextStartedLine(f),
					NextDraftRestoredLine(f, 1),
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
				checkPartsGolden(t, "next-tiny-"+lang+"-48x12", out)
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
			name := fmt.Sprintf("next-styled-%s-%s-80", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				items := sampleNextItems(tc.lang)
				typed := "Make the phone layout calmer"
				if tc.lang == "ko" {
					typed = "모바일 화면 여백을 조금 더 넉넉하게 잡아 줘"
				}
				blocks := []string{
					renderNextDock(f, NextState{Items: items}, true, typed, now),
					strings.Join(NextRows(f, NextState{Items: items[:2], Waiting: "failed"}), "\n"),
					NextStartedLine(f),
					NextDraftRestoredLine(f, 2),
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
