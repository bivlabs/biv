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

func sampleConversationRemoveTitles(lang string) (short, long string) {
	if lang == "ko" {
		return "서점 페이지 만들기",
			"동네 서점 신간과 추천 도서, 계절별 서가 묶음까지 한 화면에서 제목과 저자로 바로 찾아보는 가게 책 목록 페이지"
	}
	return "Bookshop catalog",
		"Neighborhood bookshop catalog page with seasonal shelves, stock notes, and instant search by title or author"
}

func renderConversationRemoveBlocks(f Frame, lang string, restoreBy time.Time) []string {
	shortTitle, longTitle := sampleConversationRemoveTitles(lang)
	block := func(title string) []string {
		return []string{
			ConversationRemoveLine(f, ConversationRemoval{Outcome: ConversationRemoved, Title: title, RestoreBy: restoreBy}),
			ConversationRemoveLine(f, ConversationRemoval{Outcome: ConversationRestored, Title: title}),
			ConversationRemoveLine(f, ConversationRemoval{Outcome: ConversationDeleted, Title: title}),
		}
	}
	var rows []string
	rows = append(rows, block(shortTitle)...)
	rows = append(rows, "")
	rows = append(rows, block(longTitle)...)
	rows = append(rows, "")
	rows = append(rows, block("")...)
	return rows
}

func TestConversationRemoveBehavior(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	restoreBy := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

	for _, lang := range []string{"ko", "en"} {
		t.Run(lang, func(t *testing.T) {
			c := Words(lang)
			cr := c.ConversationRemove
			for _, tmpl := range []string{
				cr.RemovedUntil, cr.Removed, cr.RemovedUntitledUntil, cr.RemovedUntitled,
				cr.Restored, cr.RestoredUntitled, cr.Deleted, cr.DeletedUntitled,
			} {
				if strings.TrimSpace(tmpl) == "" {
					t.Fatalf("empty ConversationRemove template in %q", lang)
				}
				lower := strings.ToLower(tmpl)
				for _, bad := range []string{"엔진", "에이전트", "주인님", "비브", "$", "₩", "€", "£", "¥"} {
					if strings.Contains(lower, bad) {
						t.Errorf("forbidden term %q in %q template %q", bad, lang, tmpl)
					}
				}
			}

			f80 := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			if got := ConversationRemoveLine(f80, ConversationRemoval{Outcome: "unknown", Title: "x"}); got != "" {
				t.Errorf("unknown outcome = %q, want empty", got)
			}

			shortTitle, longTitle := sampleConversationRemoveTitles(lang)
			wantNoDate := fmt.Sprintf(cr.Removed, shortTitle)
			if got := ansi.Strip(ConversationRemoveLine(f80, ConversationRemoval{Outcome: ConversationRemoved, Title: shortTitle})); !strings.Contains(got, wantNoDate) {
				t.Errorf("zero RestoreBy titled = %q, want %q", got, wantNoDate)
			}
			untitledWord := c.MovedFolder.Untitled
			if cr.LowercaseUntitled {
				untitledWord = strings.ToLower(untitledWord)
			}
			wantNoDateUntitled := fmt.Sprintf(cr.RemovedUntitled, untitledWord)
			if got := ansi.Strip(ConversationRemoveLine(f80, ConversationRemoval{Outcome: ConversationRemoved, Title: "  \n\t "})); !strings.Contains(got, wantNoDateUntitled) {
				t.Errorf("zero RestoreBy whitespace title = %q, want %q", got, wantNoDateUntitled)
			}

			wantDay := formatConversationRemoveDay(restoreBy, c.Time)
			for _, width := range []int{64, 80} {
				f := Frame{Layout: Measure(width, 24), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
				rows := renderConversationRemoveBlocks(f, lang, restoreBy)
				for i, row := range rows {
					if row == "" {
						continue
					}
					plain := ansi.Strip(row)
					if n := ansi.StringWidth(plain); n > width {
						t.Errorf("%dx24 row %d exceeds %d cells (%d): %q", width, i+1, width, n, plain)
					}
					if strings.HasSuffix(plain, " ") {
						t.Errorf("%dx24 row %d has trailing space: %q", width, i+1, plain)
					}
					if !strings.HasPrefix(plain, "  · ") {
						t.Errorf("%dx24 row %d missing quiet prefix: %q", width, i+1, plain)
					}
				}
				longRemoved := ansi.Strip(rows[4])
				if !strings.Contains(longRemoved, wantDay) || !strings.Contains(longRemoved, "…”") {
					t.Errorf("%dx24 long removed lost date or clean title trim: %q", width, longRemoved)
				}
				longRestored := ansi.Strip(rows[5])
				if !strings.Contains(longRestored, "…”") {
					t.Errorf("%dx24 long restored missing clean title trim: %q", width, longRestored)
				}
				longDeleted := ansi.Strip(rows[6])
				if !strings.Contains(longDeleted, "…”") {
					t.Errorf("%dx24 long deleted missing clean title trim: %q", width, longDeleted)
				}
				if lang == "en" && !strings.HasSuffix(longDeleted, "for good") {
					t.Errorf("%dx24 long deleted lost trailing clause: %q", width, longDeleted)
				}
				if lang == "ko" && !strings.HasSuffix(longDeleted, "완전히 지웠어요") {
					t.Errorf("%dx24 long deleted lost trailing clause: %q", width, longDeleted)
				}
				for _, idx := range []int{8, 9, 10} {
					plain := ansi.Strip(rows[idx])
					if !strings.Contains(plain, untitledWord) || strings.Contains(plain, "…") {
						t.Errorf("%dx24 untitled row %d = %q, want %q without ellipsis", width, idx, plain, untitledWord)
					}
				}
			}

			var ref []string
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
				rows := renderConversationRemoveBlocks(f, lang, restoreBy)
				plain := make([]string, len(rows))
				for i, r := range rows {
					plain[i] = ansi.Strip(r)
				}
				if ref == nil {
					ref = plain
					continue
				}
				for i := range ref {
					if plain[i] != ref[i] {
						t.Errorf("%s row %d text differs:\ngot:  %q\nwant: %q", prof.name, i+1, plain[i], ref[i])
					}
				}
			}

			darkF := Frame{Layout: Measure(80, 24), Copy: c, Theme: theme.Resolve(colorprofile.TrueColor, true)}
			if got := ConversationRemoveLine(darkF, ConversationRemoval{Outcome: ConversationRemoved, Title: shortTitle, RestoreBy: restoreBy}); !strings.Contains(got, "38;2;139;180;217m· ") {
				t.Errorf("removed row missing Info mark tone: %q", got)
			}
			if got := ConversationRemoveLine(darkF, ConversationRemoval{Outcome: ConversationRestored, Title: shortTitle}); !strings.Contains(got, "38;2;107;206;156m· ") {
				t.Errorf("restored row missing OK mark tone: %q", got)
			}
			if got := ConversationRemoveLine(darkF, ConversationRemoval{Outcome: ConversationDeleted, Title: shortTitle}); !strings.Contains(got, "38;2;235;192;91m· ") {
				t.Errorf("deleted row missing Warn mark tone: %q", got)
			}

			tinyF := Frame{Layout: Measure(52, 12), Copy: c, Theme: theme.Resolve(colorprofile.ASCII, true)}
			tinyOut := ansi.Strip(ConversationRemoveLine(tinyF, ConversationRemoval{Outcome: ConversationRemoved, Title: longTitle, RestoreBy: restoreBy}))
			if !strings.HasPrefix(tinyOut, "· ") || ansi.StringWidth(tinyOut) > 52 {
				t.Errorf("tiny removed row = %q (width %d), want prefix '· ' and <= 52", tinyOut, ansi.StringWidth(tinyOut))
			}
		})
	}
}

func TestConversationRemoveGoldens(t *testing.T) {
	t.Setenv("BIV_MOTION", "off")
	restoreBy := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

	t.Run("no-color", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		for _, lang := range []string{"ko", "en"} {
			for _, width := range []int{64, 80} {
				name := fmt.Sprintf("conversation-remove-%s-%dx24", lang, width)
				t.Run(name, func(t *testing.T) {
					f := Frame{Layout: Measure(width, 24), Copy: Words(lang), Theme: theme.Resolve(colorprofile.ASCII, true)}
					rows := renderConversationRemoveBlocks(f, lang, restoreBy)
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
			name := fmt.Sprintf("conversation-remove-styled-%s-%s-80x24", tc.mode, tc.lang)
			t.Run(name, func(t *testing.T) {
				t.Setenv("BIV_THEME", tc.mode)
				f := Frame{Layout: Measure(80, 24), Copy: Words(tc.lang), Theme: theme.Resolve(colorprofile.TrueColor, tc.dark)}
				rows := renderConversationRemoveBlocks(f, tc.lang, restoreBy)
				out := strings.Join(rows, "\n")
				if !strings.Contains(out, "\x1b[") {
					t.Fatal("styled conversation-remove rows missing ANSI sequences")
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
