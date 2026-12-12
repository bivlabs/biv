package parts

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func sampleShippedSkillTitles(lang string) []string {
	if lang == "ko" {
		return []string{
			"서버와 데이터 만들기",
			"오류 찾아 고치기",
			"비슷한 제품 살펴보기",
			"코드 정리하기",
			"코드 짜고 고치기",
			"내 데이터로 답하기",
			"디자인 방향 잡기",
			"Git으로 기록 관리하기",
			"아이디어 다듬기",
			"자연스러운 글쓰기",
			"워드·엑셀·발표·PDF 만들기",
			"웹 페이지 만들기",
			"화면 점검하기",
			"화면 다듬기",
			"마친 작업 검토하기",
			"표와 차트 한 장 보고서",
			"보안 점검하기",
			"자료 찾아 확인하기",
			"구조 설계하기",
			"사이트 올리기",
		}
	}
	return []string{
		"Building the server side",
		"Finding and fixing bugs",
		"Studying similar products",
		"Tidying existing code",
		"Writing and editing code",
		"Answering from your data",
		"Choosing a look",
		"Version history with Git",
		"Shaping an idea first",
		"Writing naturally",
		"Word, Excel, slides, PDFs",
		"Building web pages",
		"Checking how a page looks",
		"Polishing a screen",
		"Reviewing finished work",
		"One-page tables & charts",
		"Checking security",
		"Looking up from sources",
		"Planning the structure",
		"Putting a site online",
	}
}

func TestSkillsAnswerBehavior(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			sa := c.SkillsAnswer
			for _, label := range []string{sa.Title, sa.Lead, sa.Everyday, sa.Hint, sa.Empty, sa.More} {
				if strings.TrimSpace(label) == "" {
					t.Fatalf("empty SkillsAnswer label in %q", lang)
				}
				for _, bad := range []string{"엔진", "에이전트", "주인님", "비브", "프롬프트", "카탈로그", "모드", "engine", "agent", "prompt", "catalog", "mode", "all biv can do"} {
					if strings.Contains(strings.ToLower(label), bad) {
						t.Errorf("forbidden term %q in %q SkillsAnswer label %q", bad, lang, label)
					}
				}
			}

			shipped := sampleShippedSkillTitles(lang)
			if len(shipped) != 20 {
				t.Fatalf("shipped fixture len = %d, want 20", len(shipped))
			}

			for _, width := range []int{64, 80, 120} {
				f := Frame{Layout: Measure(width, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}

				emptyRows := SkillsAnswer(f, nil)
				emptyPlain := ansi.Strip(strings.Join(emptyRows, "\n"))
				if !strings.Contains(emptyPlain, sa.Title) || strings.Contains(emptyPlain, sa.Hint) {
					t.Errorf("%dx24 empty card unexpected content:\n%s", width, emptyPlain)
				}
				for i, row := range emptyRows {
					plain := ansi.Strip(row)
					if n := ansi.StringWidth(plain); n > width {
						t.Errorf("%dx24 empty row %d exceeds %d (%d): %q", width, i+1, width, n, plain)
					}
					if strings.HasSuffix(plain, " ") {
						t.Errorf("%dx24 empty row %d has trailing space: %q", width, i+1, plain)
					}
				}

				three := shipped[:3]
				threeRows := SkillsAnswer(f, three)
				threePlain := ansi.Strip(strings.Join(threeRows, "\n"))
				for _, title := range three {
					if !strings.Contains(threePlain, title) {
						t.Errorf("%dx24 3-title card missing %q:\n%s", width, title, threePlain)
					}
				}
				if !strings.Contains(threePlain, sa.Lead) || !strings.Contains(threePlain, sa.Hint) {
					t.Errorf("%dx24 3-title card missing lead or hint:\n%s", width, threePlain)
				}

				fullRows := SkillsAnswer(f, shipped)
				fullPlain := ansi.Strip(strings.Join(fullRows, "\n"))
				if len(fullRows) > 19 {
					t.Errorf("%dx24 20-title card height = %d, want <= 19:\n%s", width, len(fullRows), fullPlain)
				}
				for _, title := range shipped {
					if !strings.Contains(fullPlain, title) {
						t.Errorf("%dx24 20-title card truncated or dropped %q:\n%s", width, title, fullPlain)
					}
				}
				for i, row := range fullRows {
					plain := ansi.Strip(row)
					if n := ansi.StringWidth(plain); n > width {
						t.Errorf("%dx24 20-title row %d exceeds %d (%d): %q", width, i+1, width, n, plain)
					}
					if strings.HasSuffix(plain, " ") {
						t.Errorf("%dx24 20-title row %d has trailing space: %q", width, i+1, plain)
					}
				}

				many := make([]string, 0, 64)
				many = append(many, shipped...)
				for n := 21; n <= 64; n++ {
					many = append(many, fmt.Sprintf("Extra skill %d", n))
				}
				manyRows := SkillsAnswer(f, many)
				manyPlain := ansi.Strip(strings.Join(manyRows, "\n"))
				if len(manyRows) > 19 {
					t.Errorf("%dx24 64-title card height = %d, want <= 19:\n%s", width, len(manyRows), manyPlain)
				}
				wantMore := fmt.Sprintf(sa.More, 44)
				if !strings.Contains(manyPlain, wantMore) {
					t.Errorf("%dx24 64-title card missing overflow note %q:\n%s", width, wantMore, manyPlain)
				}
				if strings.Contains(manyPlain, "Extra skill 21") {
					t.Errorf("%dx24 64-title card should cap at 20 shown:\n%s", width, manyPlain)
				}
			}

			f64 := Frame{Layout: Measure(64, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			longTitles := []string{"A very long custom skill title added by the person that definitely exceeds sixty four cells on a narrow terminal"}
			longRows := SkillsAnswer(f64, longTitles)
			longPlain := ansi.Strip(strings.Join(longRows, "\n"))
			if !strings.Contains(longPlain, "…") {
				t.Errorf("long custom title not trimmed with …:\n%s", longPlain)
			}
			for i, row := range longRows {
				if n := ansi.StringWidth(ansi.Strip(row)); n > 64 {
					t.Errorf("long custom title row %d exceeds 64 (%d): %q", i+1, n, ansi.Strip(row))
				}
			}

			for _, width := range []int{52, 36} {
				fTiny := Frame{Layout: Measure(width, 12), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
				for _, list := range [][]string{nil, shipped[:3], shipped} {
					rows := SkillsAnswer(fTiny, list)
					if len(rows) == 0 || len(rows) > 3 {
						t.Errorf("tiny %d returned %d rows, want 1..3", width, len(rows))
					}
					for i, row := range rows {
						if n := ansi.StringWidth(ansi.Strip(row)); n > width {
							t.Errorf("tiny %d row %d exceeds %d (%d): %q", width, i+1, width, n, ansi.Strip(row))
						}
					}
				}
			}

			t.Setenv("NO_COLOR", "")
			var ref string
			for _, prof := range []struct {
				name string
				p    colorprofile.Profile
				dark bool
			}{
				{"truecolor-dark", colorprofile.TrueColor, true},
				{"truecolor-light", colorprofile.TrueColor, false},
				{"ansi256-dark", colorprofile.ANSI256, true},
				{"ansi-dark", colorprofile.ANSI, true},
				{"ascii", colorprofile.ASCII, true},
			} {
				f := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(prof.p, prof.dark)}
				out := strings.Join(SkillsAnswer(f, shipped), "\n")
				plain := ansi.Strip(out)
				if prof.p != colorprofile.ASCII && out == plain {
					t.Fatalf("%s rendered without ANSI color", prof.name)
				}
				if ref == "" {
					ref = plain
					continue
				}
				if plain != ref {
					t.Errorf("%s text differs from truecolor-dark:\ngot:\n%s\nwant:\n%s", prof.name, plain, ref)
				}
			}
		})
	}
}

func TestSkillsAnswerGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			shipped := sampleShippedSkillTitles(lang)
			cases := []struct {
				tag    string
				titles []string
			}{
				{"20", shipped},
				{"3", shipped[:3]},
				{"empty", nil},
			}
			for _, tc := range cases {
				for _, width := range []int{64, 80} {
					name := fmt.Sprintf("skills-answer-%s-%s-%dx24", tc.tag, lang, width)
					t.Run(name, func(t *testing.T) {
						f := Frame{Layout: Measure(width, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
						rows := SkillsAnswer(f, tc.titles)
						for i, row := range rows {
							plain := ansi.Strip(row)
							if n := ansi.StringWidth(plain); n > width {
								t.Errorf("row %d exceeds %d cells (%d): %q", i+1, width, n, plain)
							}
							if strings.HasSuffix(plain, " ") {
								t.Errorf("row %d has trailing space: %q", i+1, plain)
							}
							rows[i] = plain
						}
						checkPartsGolden(t, name, strings.Join(rows, "\n"))
					})
				}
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
			name := fmt.Sprintf("skills-answer-styled-%s-%s-80x24", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				rows := SkillsAnswer(f, sampleShippedSkillTitles(tc.lang))
				out := strings.Join(rows, "\n")
				if !strings.Contains(out, "\x1b[38;2;") {
					t.Fatal("styled skills answer card missing ANSI color sequences")
				}
				for i, row := range rows {
					if n := ansi.StringWidth(row); n > 80 {
						t.Errorf("row %d exceeds 80 cells (%d): %q", i+1, n, ansi.Strip(row))
					}
				}
				checkPartsGolden(t, name, out)
			})
		}
	})
}
