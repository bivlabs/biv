package screen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

func conversation(lang string) view.State {
	word := func(en, ko string) string {
		if lang == "ko" {
			return ko
		}
		return en
	}
	s := view.State{Items: map[p.ItemID]p.Item{}, ActiveTurns: map[p.TurnID]p.Turn{"preview": {ID: "preview"}}}
	add := func(i p.Item) {
		i.ID = p.ItemID(fmt.Sprintf("item-%d", len(s.Order)))
		i.Turn = "preview"
		s.Order = append(s.Order, i.ID)
		s.Items[i.ID] = i
	}
	add(p.Item{Kind: p.ItemMessage, Role: p.RoleUser, State: p.ItemCompleted, Text: word("Check the bookshop page.", "서점 페이지를 확인해 줘.")})
	add(p.Item{Kind: p.ItemThinking, State: p.ItemCompleted, Display: p.Display{Done: word("Picked the pages to check.", "확인할 페이지를 골랐어요.")}})
	add(p.Item{Kind: p.ItemPlan, State: p.ItemRunning, Display: p.Display{Title: word("Page checks", "페이지 확인 순서")},
		Detail: &p.ItemDetail{Plan: &p.PlanDetail{Steps: []p.PlanStep{{Title: word("Open the page", "페이지 열기"), Status: "done"}}}}})
	add(p.Item{Kind: p.ItemTool, State: p.ItemRunning, Display: p.Display{Doing: word("Reading the opening hours", "영업시간을 읽고 있어요.")}})
	add(p.Item{Kind: p.ItemQuestion, State: p.ItemCompleted, Display: p.Display{Title: word("Which branch?", "어느 지점인가요?"), Done: word("Downtown selected", "시내 지점을 골랐어요.")}})
	add(p.Item{Kind: p.ItemApproval, State: p.ItemRunning, Display: p.Display{Title: word("Send the preview?", "미리보기를 보낼까요?")}})
	add(p.Item{Kind: p.ItemNotice, State: p.ItemCompleted, Display: p.Display{Title: word("Preview saved locally.", "미리보기를 이 폴더에 저장했어요.")}})
	add(p.Item{Kind: p.ItemEvidence, State: p.ItemCompleted, Display: p.Display{Title: word("What was checked", "확인한 내용")},
		Detail: &p.ItemDetail{Evidence: &p.EvidenceDetail{Lines: []p.EvidenceLine{
			{Text: word("Hours are visible.", "영업시간이 보여요."), Mark: "checked"},
			{Text: word("Contact link did not open.", "문의 링크가 열리지 않았어요."), Mark: "failed"},
		}}}})
	add(p.Item{Kind: p.ItemError, State: p.ItemFailed, Display: p.Display{Title: word("Could not reach the map.", "지도에 연결하지 못했어요."),
		Next: word("Try again when online.", "인터넷에 연결되면 다시 해 보세요.")}})
	add(p.Item{Kind: "future", State: p.ItemCompleted, Display: p.Display{Title: word("Notes saved.", "메모를 저장했어요.")}})
	add(p.Item{Kind: p.ItemMessage, Role: p.RoleBiv, State: p.ItemRunning, Text: word("**Hours** are on the page.", "페이지에 **영업시간**이 있어요.")})
	return s
}

func TestConversationFrames(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("BIV_THEME", "dark")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("BIV_SCREEN", "full")
	dir := filepath.Join(t.TempDir(), "bookshop")
	synctest.Test(t, func(t *testing.T) {
		for _, lang := range []string{"ko", "en"} {
			for _, size := range [][2]int{{80, 24}, {120, 36}} {
				w, h := size[0], size[1]
				m := New(Options{Language: lang, Workspace: dir}, nil)
				m.Update(tea.WindowSizeMsg{Width: w, Height: h})
				s := conversation(lang)
				m.Update(s)
				frame := m.View().Content
				plain := ansi.Strip(frame)
				rows := strings.Split(plain, "\n")
				if len(rows) != h || !strings.Contains(plain, s.Items[s.Order[0]].Text) || !strings.Contains(plain, "▍") {
					t.Fatalf("conversation clipped at %dx%d:\n%s", w, h, plain)
				}
				for _, line := range rows {
					if ansi.StringWidth(line) > w {
						t.Fatalf("row wider than %d cells: %q", w, line)
					}
				}
				save := func(name, contents string) {
					t.Helper()
					if os.Getenv("BIV_UPDATE_ITEM_GOLDENS") == "1" {
						if err := os.WriteFile(filepath.Join("testdata", name+".golden"), []byte(contents+"\n"), 0644); err != nil {
							t.Fatal(err)
						}
					}
					checkGolden(t, name, contents)
				}
				save(fmt.Sprintf("conversation-%s-%dx%d", lang, w, h), plain)
				if lang == "ko" && w == 80 {
					t.Setenv("NO_COLOR", "")
					m.Update(tea.ColorProfileMsg{Profile: m.profile})
					save("conversation-ko-80x24-dark", m.View().Content)
					t.Setenv("NO_COLOR", "1")
				}
			}
		}
	})
}

func TestRenameRowFrames(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("BIV_THEME", "dark")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("BIV_SCREEN", "full")
	dir := filepath.Join(t.TempDir(), "bookshop")
	synctest.Test(t, func(t *testing.T) {
		for _, lang := range []string{"en", "ko"} {
			word := func(en, ko string) string {
				if lang == "ko" {
					return ko
				}
				return en
			}
			s := view.State{Items: map[p.ItemID]p.Item{}, ActiveTurns: map[p.TurnID]p.Turn{"preview": {ID: "preview"}}}
			add := func(i p.Item) {
				i.ID, i.Turn = p.ItemID(fmt.Sprintf("item-%d", len(s.Order))), "preview"
				s.Order = append(s.Order, i.ID)
				s.Items[i.ID] = i
			}
			rename := func(done string, files ...string) {
				add(p.Item{Kind: p.ItemTool, State: p.ItemCompleted, Display: p.Display{Title: word("Rename", "이름 바꾸기"), Done: done},
					Detail: &p.ItemDetail{Tool: "rename_symbol", Paths: files}})
			}
			add(p.Item{Kind: p.ItemMessage, Role: p.RoleUser, State: p.ItemCompleted, Text: word("Rename fetchUser to loadUser everywhere.", "fetchUser를 loadUser로 전부 바꿔 줘.")})
			rename(word("Renamed fetchUser → loadUser (1 file)", "이름 바꿈: fetchUser → loadUser (파일 1개)"), "api/user.go")
			rename(word("Renamed loadUser → getUser (3 files)", "이름 바꿈: loadUser → getUser (파일 3개)"), "api/user.go", "api/user_test.go", "cmd/main.go")
			m := New(Options{Language: lang, Workspace: dir}, nil)
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			m.Update(s)
			plain := ansi.Strip(m.View().Content)
			for _, line := range strings.Split(plain, "\n") {
				if ansi.StringWidth(line) > 80 {
					t.Fatalf("row wider than 80 cells: %q", line)
				}
			}
			name := "rename-row-" + lang + "-80x24"
			if os.Getenv("BIV_UPDATE_ITEM_GOLDENS") == "1" {
				if err := os.WriteFile(filepath.Join("testdata", name+".golden"), []byte(plain+"\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			checkGolden(t, name, plain)
		}
	})
}

func sourcesPagesItem(lang string, pages ...string) p.Item {
	count := "Checked 2 sources: docs.example, news.example"
	if lang == "ko" {
		count = "자료 2개를 확인했어요: docs.example, news.example"
	}
	return p.Item{ID: "sources", Turn: "preview", Kind: p.ItemNotice, State: p.ItemCompleted,
		Text:   strings.Join(append([]string{count}, pages...), "\n"),
		Detail: &p.ItemDetail{Notice: &p.NoticeDetail{Kind: "sources"}}}
}

func sourcesPagesPages(lang string) []string {
	if lang == "ko" {
		return []string{"영업시간 안내 (2026-03-01) — https://docs.example/a", "https://news.example/b (발행일 미상)"}
	}
	return []string{"Opening hours (2026-03-01) — https://docs.example/a", "https://news.example/b (undated)"}
}

func sourcesPagesFrame(t *testing.T, lang string, item p.Item, details bool) string {
	t.Helper()
	m := New(Options{Language: lang, Workspace: t.TempDir()}, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	s := view.State{Items: map[p.ItemID]p.Item{item.ID: item}, Order: []p.ItemID{item.ID}, ActiveTurns: map[p.TurnID]p.Turn{"preview": {ID: "preview"}}}
	m.Update(s)
	if details {
		press(m, 'o', true)
	}
	return ansi.Strip(m.View().Content)
}

func sourcesPagesRow(t *testing.T, frame string) string {
	t.Helper()
	var rows []string
	for _, line := range strings.Split(frame, "\n") {
		if strings.Contains(line, "▸ ") {
			rows = append(rows, line)
		}
	}
	if len(rows) != 1 {
		t.Fatalf("want one sources row, got %q", rows)
	}
	return rows[0]
}

func TestSourcesPagesRowAndDetails(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("BIV_THEME", "dark")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("BIV_SCREEN", "full")
	save := func(name, contents string) {
		t.Helper()
		if os.Getenv("BIV_UPDATE_ITEM_GOLDENS") == "1" {
			if err := os.WriteFile(filepath.Join("testdata", name+".golden"), []byte(contents+"\n"), 0644); err != nil {
				t.Fatal(err)
			}
		}
		checkGolden(t, name, contents)
	}
	synctest.Test(t, func(t *testing.T) {
		for _, lang := range []string{"en", "ko"} {
			pages := sourcesPagesPages(lang)
			first := sourcesPagesItem(lang)
			row := sourcesPagesRow(t, sourcesPagesFrame(t, lang, sourcesPagesItem(lang, pages...), false))
			if row != sourcesPagesRow(t, sourcesPagesFrame(t, lang, first, false)) {
				t.Fatalf("%s: page lines changed the conversation row:\n%s", lang, row)
			}
			for _, page := range pages {
				if strings.Contains(row, page) {
					t.Fatalf("%s: row shows a page line %q", lang, page)
				}
			}
			save("sources-pages-"+lang+"-80x24", row)
			frame := sourcesPagesFrame(t, lang, sourcesPagesItem(lang, pages...), true)
			for _, page := range pages {
				if !strings.Contains(frame, page) {
					t.Fatalf("%s: details miss page line %q:\n%s", lang, page, frame)
				}
			}
			if bare := sourcesPagesFrame(t, lang, first, true); strings.Contains(bare, pages[0]) {
				t.Fatalf("%s: details of a one-line notice list a page:\n%s", lang, bare)
			}
		}
	})
}
