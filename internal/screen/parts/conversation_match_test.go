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

func sampleConversationMatches(lang string, now time.Time) []ConversationMatch {
	if lang == "ko" {
		return []ConversationMatch{
			{
				Role:    "user",
				At:      now.Add(-4 * time.Hour),
				Now:     now,
				Excerpt: "새 점심 메뉴판의 거래명세서 금액을 항목별로 정리해 주세요.",
				Query:   "거래명세서",
			},
			{
				Role:    "assistant",
				At:      now.Add(-20 * time.Minute),
				Now:     now,
				Excerpt: "가게 안내 페이지의 거래명세서 다운로드 버튼과 모바일 표 배치를 함께 확인했어요.",
				Query:   "거래명세서",
			},
			{
				Role:    "user",
				At:      now.AddDate(0, 0, -4),
				Now:     now,
				Excerpt: "지난달에 보낸 점심 세트 견적서와 거래명세서 합계를 한 표로 묶어 줄 수 있어요?",
				Query:   "거래명세서 합계",
			},
			{
				Role:    "assistant",
				Now:     now,
				Excerpt: "요청하신 점심 메뉴 가격표와 거래명세서 항목을 확인해 두었어요.",
				Query:   "거래명세서",
			},
		}
	}
	return []ConversationMatch{
		{
			Role:    "user",
			At:      now.Add(-4 * time.Hour),
			Now:     now,
			Excerpt: "Please price the invoice for the new lunch menu.",
			Query:   "invoice",
		},
		{
			Role:    "assistant",
			At:      now.Add(-20 * time.Minute),
			Now:     now,
			Excerpt: "I updated the invoice totals on the shop page and checked the mobile layout.",
			Query:   "invoice",
		},
		{
			Role:    "user",
			At:      now.AddDate(0, 0, -4),
			Now:     now,
			Excerpt: "Can you combine last month's lunch estimate and invoice totals into one table?",
			Query:   "invoice totals",
		},
		{
			Role:    "assistant",
			Now:     now,
			Excerpt: "Checked the lunch menu prices and the matching invoice rows for you.",
			Query:   "invoice",
		},
	}
}

func TestConversationMatchLineBehavior(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	loc := time.FixedZone("KST", 9*3600)
	now := time.Date(2026, 11, 29, 0, 30, 0, 0, loc)

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			samples := sampleConversationMatches(lang, now)

			tiny := Frame{Layout: Measure(52, 12), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			if got := ConversationMatchLine(tiny, samples[0]); got != "" {
				t.Errorf("Tiny ConversationMatchLine = %q, want empty", got)
			}

			f80 := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			if got := ConversationMatchLine(f80, ConversationMatch{Role: "user", Query: "invoice"}); got != "" {
				t.Errorf("empty excerpt = %q, want empty", got)
			}

			t.Setenv("NO_COLOR", "1")
			userRow := ansi.Strip(ConversationMatchLine(f80, samples[0]))
			if !strings.Contains(userRow, c.Find.WhoYou) || !strings.Contains(userRow, c.MemoryList.Yesterday) || !strings.Contains(userRow, "["+samples[0].Query+"]") {
				t.Errorf("user yesterday row = %q, want speaker %q, %q, [%s]", userRow, c.Find.WhoYou, c.MemoryList.Yesterday, samples[0].Query)
			}

			bivRow := ansi.Strip(ConversationMatchLine(f80, samples[1]))
			if !strings.Contains(bivRow, c.Find.WhoBiv) || !strings.Contains(bivRow, c.MemoryList.Today) || !strings.Contains(bivRow, "["+samples[1].Query+"]") {
				t.Errorf("biv today row = %q, want speaker %q, %q, [%s]", bivRow, c.Find.WhoBiv, c.MemoryList.Today, samples[1].Query)
			}

			olderRow := ansi.Strip(ConversationMatchLine(f80, samples[2]))
			wantDate := samples[2].At.In(loc).Format("2006-01-02 15:04")
			if !strings.Contains(olderRow, wantDate) {
				t.Errorf("older row = %q, want date %q", olderRow, wantDate)
			}

			noTimeRow := ansi.Strip(ConversationMatchLine(f80, samples[3]))
			if strings.Contains(noTimeRow, "· ·") || !strings.Contains(noTimeRow, c.Find.WhoBiv) {
				t.Errorf("no-time row = %q, unexpected separator or missing speaker", noTimeRow)
			}

			multi := samples[0]
			multi.Query = "nonexistent " + samples[0].Query
			multiRow := ansi.Strip(ConversationMatchLine(f80, multi))
			if !strings.Contains(multiRow, "["+samples[0].Query+"]") {
				t.Errorf("multi-word fallback row = %q, want [%s]", multiRow, samples[0].Query)
			}

			t.Setenv("NO_COLOR", "")
			styledFrame := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.TrueColor, true)}
			styledRow := ConversationMatchLine(styledFrame, samples[0])
			if !strings.Contains(styledRow, "\x1b[") {
				t.Errorf("styled row missing ANSI highlight: %q", styledRow)
			}
			plainStyled := ansi.Strip(styledRow)
			if strings.Contains(plainStyled, "["+samples[0].Query+"]") || !strings.Contains(plainStyled, samples[0].Query) {
				t.Errorf("styled row should highlight via Theme.Hit without brackets: %q", plainStyled)
			}
		})
	}

	t.Setenv("NO_COLOR", "1")
	fEN := Frame{Layout: Measure(80, 24), Copy: Words("en"), Theme: theme.Resolve(colorprofile.ASCII, true)}
	enRow := ansi.Strip(ConversationMatchLine(fEN, ConversationMatch{
		Role:    "user",
		At:      now.Add(-4 * time.Hour),
		Now:     now,
		Excerpt: "Please price the invoice for the new lunch menu.",
		Query:   "invoice",
	}))
	if !strings.Contains(enRow, "…price the [invoice] for the new lunch…") {
		t.Errorf("EN right edge clipped mid-word: %q", enRow)
	}

	fKO := Frame{Layout: Measure(64, 24), Copy: Words("ko"), Theme: theme.Resolve(colorprofile.ASCII, true)}
	koUnspaced := ansi.Strip(ConversationMatchLine(fKO, ConversationMatch{
		Role:    "user",
		At:      now.Add(-4 * time.Hour),
		Now:     now,
		Excerpt: "점심메뉴판의거래명세서금액을항목별로빠짐없이정리해주세요",
		Query:   "거래명세서",
	}))
	if !strings.Contains(koUnspaced, "[거래명세서]") || !strings.HasSuffix(koUnspaced, "…”") || ansi.StringWidth(koUnspaced) > fKO.Block-4 {
		t.Errorf("spaceless Korean match line unexpected: %q", koUnspaced)
	}
}

func TestConversationMatchGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	loc := time.FixedZone("KST", 9*3600)
	now := time.Date(2026, 11, 29, 0, 30, 0, 0, loc)

	renderInCard := func(f Frame, lang string) string {
		samples := sampleConversationMatches(lang, now)
		title := "Menu"
		cardTitle, hint := "Conversations", "Enter Open  ↑↓ Move  Esc Close"
		if lang == "ko" {
			title = "메뉴판"
			cardTitle, hint = "대화 목록", "Enter 열기  ↑↓ 이동  Esc 닫기"
		}
		var body []string
		for i, m := range samples {
			if i > 0 {
				body = append(body, "")
			}
			head := "✓   " + title
			if i == 0 {
				head = "! ▸ " + title
			}
			body = append(body, head, ConversationMatchLine(f, m))
		}
		rows, _ := f.Card(cardTitle, fmt.Sprintf("%d", len(samples)), hint, body, 0, 20, f.Theme.Accent)
		return strings.Join(rows, "\n")
	}

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			for _, w := range []int{64, 80, 120} {
				name := fmt.Sprintf("conversation-match-%s-%d", lang, w)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(w, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					out := ansi.Strip(renderInCard(f, lang))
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
		}{
			{"ko", "dark", true},
			{"ko", "light", false},
			{"en", "dark", true},
			{"en", "light", false},
		} {
			name := fmt.Sprintf("conversation-match-styled-%s-%s-80", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				out := renderInCard(f, tc.lang)
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled card missing ANSI sequences")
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
