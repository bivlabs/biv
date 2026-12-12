package screen

import (
	"encoding/json"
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

func detailState(items ...p.Item) view.State {
	s := view.State{Items: map[p.ItemID]p.Item{}}
	for _, i := range items {
		s.Order = append(s.Order, i.ID)
		s.Items[i.ID] = i
	}
	return s
}

func press(m *Model, key rune, ctrl bool) tea.Cmd {
	k := tea.KeyPressMsg{Code: key}
	if ctrl {
		k.Mod = tea.ModCtrl
	}
	_, cmd := m.Update(k)
	return cmd
}

func TestDetailFrames(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	for _, language := range []string{"en", "ko"} {
		t.Run(language, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				word := func(en, ko string) string {
					if language == "ko" {
						return ko
					}
					return en
				}
				chunk := &p.ItemDetail{Plan: &p.PlanDetail{Page: word("Opening the bookshop", "서점 문 열기"), Steps: []p.PlanStep{
					{Status: "done", Title: word("Check the hours", "영업시간 확인")}, {Status: "doing", Title: word("Update the sign", "안내판 수정")},
				}}}
				encoded, err := json.Marshal(chunk)
				if err != nil {
					t.Fatal(err)
				}
				c, calls := detailPeer(t, map[p.BlobRef]string{"blob:plan": string(encoded)})
				fixtures := []p.Item{
					{ID: "tool", Kind: p.ItemTool, State: p.ItemCompleted, Display: p.Display{Done: word("Updated opening hours", "영업시간을 수정했어요")}, Detail: &p.ItemDetail{
						Tool: "edit_file", Paths: []string{"hours.go"}, Edit: &p.EditDetail{Old: "return 9\n", New: "return 10\n"}, Output: `{"bytes":24}`,
					}},
					{ID: "rename", Kind: p.ItemTool, State: p.ItemCompleted, Display: p.Display{Title: word("Rename", "이름 바꾸기"),
						Done: word("Renamed fetchUser → loadUser (3 files)", "이름 바꿈: fetchUser → loadUser (파일 3개)")}, Detail: &p.ItemDetail{
						Tool: "rename_symbol", Paths: []string{"api/user.go", "api/user_test.go", "cmd/main.go"}, Edit: &p.EditDetail{Old: "fetchUser", New: "loadUser"},
						Output: `{"state":"renamed","files_changed":3,"files":["api/user.go","api/user_test.go","cmd/main.go"]}`,
					}},
					{ID: "evidence", Kind: p.ItemEvidence, Open: &p.ItemOpen{Kind: "page"}, Display: p.Display{Title: word("Page checks", "페이지 확인")}, Detail: &p.ItemDetail{Evidence: &p.EvidenceDetail{
						Commands: []p.CommandCheck{{Command: "check hours", Result: "passed", ExitCode: new(0)}, {Command: "check links", Result: "failed", ExitCode: new(1)}},
						Gaps:     []p.EvidenceGap{{Detail: word("Mobile layout not checked.", "모바일 화면은 확인하지 못했어요.")}},
						Sources:  []string{"bookshop.example/hours"},
					}}},
					sourcesPagesItem(language, sourcesPagesPages(language)...),
					{ID: "chunk", Kind: p.ItemPlan, Display: p.Display{Title: word("Shop plan", "서점 계획")}, DetailRef: "blob:plan"},
				}
				for _, i := range fixtures {
					for _, size := range [][2]int{{80, 24}, {120, 36}} {
						w, h := size[0], size[1]
						m := New(Options{Language: language, Connection: c}, nil)
						m.accounts.checked = true
						m.Update(tea.WindowSizeMsg{Width: w, Height: h})
						m.Update(detailState(i))
						cmd := press(m, 'o', true)
						if i.DetailRef != "" {
							if cmd == nil || !strings.Contains(m.View().Content, m.frame.Copy.Detail.Loading) {
								t.Fatal("missing loading frame")
							}
							m.Update(cmd())
							for _, offset := range []int{0, len(encoded) / 2} {
								var req p.BlobReadParams
								msg := <-calls
								if msg.Method != "blob/read" || json.Unmarshal(msg.Params, &req) != nil || req.Blob != i.DetailRef || req.Offset != int64(offset) {
									t.Fatalf("wrong chunk: %s", msg.Params)
								}
							}
						}
						frame := ansi.Strip(m.View().Content)
						name := fmt.Sprintf("detail-%s-%s-%dx%d", i.ID, language, w, h)
						for _, line := range strings.Split(frame, "\n") {
							if ansi.StringWidth(line) > w {
								t.Fatalf("%s too wide: %q", name, line)
							}
						}
						if os.Getenv("BIV_UPDATE_DETAIL_GOLDENS") == "1" {
							if err := os.WriteFile(filepath.Join("testdata", name+".golden"), []byte(frame+"\n"), 0644); err != nil {
								t.Fatal(err)
							}
						}
						checkGolden(t, name, frame)
					}
				}
			})
		})
	}
}

func TestFocusAndPreview(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("NO_COLOR", "1")
	synctest.Test(t, func(t *testing.T) {
		c, calls := detailPeer(t, nil)
		m := New(Options{Connection: c}, nil)
		m.accounts.checked = true
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		open := p.Item{ID: "opaque", Kind: p.ItemTool, Display: p.Display{Title: "First"}, Open: &p.ItemOpen{Kind: "text"}}
		m.Update(detailState(open, p.Item{ID: "last", Display: p.Display{Title: "Latest"}}))
		hint := m.frame.Copy.OpenResult
		press(m, 'o', true)
		if frame := m.View().Content; !strings.Contains(frame, "Latest") || strings.Contains(frame, hint) {
			t.Fatal(frame)
		}
		press(m, tea.KeyEscape, false)
		m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
		press(m, tea.KeyUp, false)
		press(m, 'o', true)
		if !strings.Contains(m.View().Content, "Item 2 / 2") {
			t.Fatal("typing should keep the focus")
		}
		press(m, tea.KeyEscape, false)
		press(m, tea.KeyBackspace, false)
		press(m, tea.KeyUp, false)
		for _, overlay := range []bool{false, true} {
			if overlay {
				press(m, 'o', true)
			}
			if !strings.Contains(m.View().Content, hint) {
				t.Fatal(m.View().Content)
			}
			cmd := press(m, 'p', true)
			if cmd == nil {
				t.Fatal("action and hint disagree")
			}
			if err := cmd(); err != nil {
				t.Fatal(err)
			}
			msg := <-calls
			if msg.Method != "preview/open" || string(msg.Params) != `{"item":"opaque"}` {
				t.Fatalf("unexpected request: %+v", msg)
			}
		}
		press(m, tea.KeyEscape, false)
		press(m, tea.KeyDown, false)
		if strings.Contains(m.View().Content, hint) || press(m, 'p', true) != nil || len(calls) != 0 {
			t.Fatal("extra preview or stale hint")
		}
	})
}

func TestResultCardOpensItsResult(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("NO_COLOR", "1")
	synctest.Test(t, func(t *testing.T) {
		c, calls := detailPeer(t, nil)
		m := New(Options{Connection: c}, nil)
		m.accounts.checked = true
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		card := p.Item{ID: "card", Kind: p.ItemEvidence, State: p.ItemCompleted, Display: p.Display{Title: "Checks"}, Open: &p.ItemOpen{Kind: "page"},
			Detail: &p.ItemDetail{Evidence: &p.EvidenceDetail{Files: []string{"index.html"}, Lines: []p.EvidenceLine{{Mark: "checked", Text: "Page opens"}}}}}
		m.Update(detailState(p.Item{ID: "reply", Kind: p.ItemMessage, Role: p.RoleBiv, Text: "Your page is ready."}, card))
		words := m.frame.Copy
		frame := ansi.Strip(m.View().Content)
		if !strings.Contains(frame, "["+words.Evidence.Open+"]  "+words.Evidence.Details) || strings.Contains(frame, words.OpenResult) {
			t.Fatal(frame)
		}
		cmd := press(m, 'p', true)
		if cmd == nil {
			t.Fatal("action and card disagree")
		}
		if err := cmd(); err != nil {
			t.Fatal(err)
		}
		if msg := <-calls; msg.Method != "preview/open" || string(msg.Params) != `{"item":"card"}` {
			t.Fatalf("unexpected request: %+v", msg)
		}
	})
}

func TestDetailScrollFailureAndLateReply(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("BIV_SCREEN", "full")
	synctest.Test(t, func(t *testing.T) {
		text := "FIRST\n" + strings.Repeat("중간 줄\n", 60) + "LAST"
		c, _ := detailPeer(t, map[p.BlobRef]string{"blob:text": text})
		m := New(Options{Connection: c}, nil)
		m.accounts.checked = true
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		item := p.Item{ID: "hidden-run-id", Kind: p.ItemMessage, TextRef: "blob:text"}
		m.Update(detailState(item))
		loaded := press(m, 'o', true)()
		m.Update(loaded)
		for _, step := range []struct {
			key         rune
			first, last bool
		}{{tea.KeyHome, true, false}, {tea.KeyPgDown, false, false}, {tea.KeyPgUp, true, false}, {tea.KeyEnd, false, true}} {
			press(m, step.key, false)
			frame := m.View().Content
			if strings.Contains(frame, "FIRST") != step.first || strings.Contains(frame, "LAST") != step.last || strings.Contains(frame, string(item.ID)) {
				t.Fatal(frame)
			}
		}
		press(m, tea.KeyEscape, false)
		item.TextRef = "blob:missing"
		m.Update(detailState(item))
		cmd := press(m, 'o', true)
		m.Update(loaded)
		if !strings.Contains(m.View().Content, "Loading…") {
			t.Fatal("old reply populated the new overlay")
		}
		m.Update(cmd())
		if frame := m.View().Content; !strings.Contains(frame, m.frame.Copy.Detail.Unavailable) || strings.Contains(frame, "private wire") || strings.Contains(frame, "FIRST") {
			t.Fatal(frame)
		}
	})
}

func TestDetailOfCommittedItemResolvesReferencedCode(t *testing.T) {
	t.Setenv("BIV_SCREEN", "")
	t.Setenv("NO_COLOR", "1")
	synctest.Test(t, func(t *testing.T) {
		c, _ := detailPeer(t, map[p.BlobRef]string{
			"blob:record": `{"tool":"read_file","paths":["hours.go"],"output_ref":"blob:code"}`,
			"blob:code":   "package shop\nconst Opening = 10",
		})
		m := New(Options{Connection: c}, nil)
		m.accounts.checked = true
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		old := p.Item{ID: "a", Kind: p.ItemTool, State: p.ItemCompleted, DetailRef: "blob:record", Display: p.Display{Title: "Shop hours"}, Open: &p.ItemOpen{Kind: "text"}}
		next := p.Item{ID: "b", Kind: p.ItemThinking, State: p.ItemCompleted}
		m.Update(detailState(old, next))
		press(m, tea.KeyUp, false)
		frame := m.View()
		if frame.AltScreen || !strings.Contains(frame.Content, "› Item 1 · Shop hours") || !strings.Contains(frame.Content, m.frame.Copy.OpenResult) {
			t.Fatal("committed item has no live focus", frame.Content)
		}
		m.Update(press(m, 'o', true)())
		frame = m.View()
		if !frame.AltScreen || !strings.Contains(frame.Content, "┌ go") || !strings.Contains(frame.Content, "const Opening = 10") || strings.Contains(frame.Content, "blob:") {
			t.Fatal(frame.Content)
		}
		press(m, tea.KeyEscape, false)
		if m.View().AltScreen || strings.Contains(m.View().Content, "const Opening") || !strings.Contains(m.View().Content, "› Item 1") {
			t.Fatal("did not return to the same inline item")
		}
	})
}

func TestDetailKeepsTheReplyARecheckReplaced(t *testing.T) {
	t.Setenv("BIV_SCREEN", "full")
	t.Setenv("NO_COLOR", "1")
	synctest.Test(t, func(t *testing.T) {
		c, _ := detailPeer(t, map[p.BlobRef]string{"blob:first": "An earlier note."})
		m := New(Options{Connection: c}, nil)
		m.accounts.checked = true
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		reply := func(id p.ItemID, turn p.TurnID) p.Item {
			return p.Item{ID: id, Turn: turn, Kind: p.ItemMessage, Role: p.RoleBiv, State: p.ItemCompleted, Display: p.Display{Title: "Biv's reply"}}
		}
		first, answer, next := reply("first", "t"), reply("answer", "t"), reply("next", "u")
		first.Superseded, first.TextRef, first.Display = true, "blob:first", p.Display{Title: "Earlier note", Doing: "Earlier note folded · rechecking"}
		answer.Text, next.Text = "The final answer.", "Another turn."
		m.Update(detailState(first, answer, next))
		if press(m, 'o', true) != nil || strings.Contains(ansi.Strip(m.View().Content), "Earlier note") {
			t.Fatal("a reply of another turn shows the replaced reply")
		}
		press(m, tea.KeyEscape, false)
		press(m, tea.KeyUp, false)
		cmd := press(m, 'o', true)
		if cmd == nil {
			t.Fatal("the replaced reply's text was not read")
		}
		m.Update(cmd())
		frame := ansi.Strip(m.View().Content)
		if at := strings.Index(frame, "An earlier note."); at < 0 || !strings.Contains(frame, "▸ Earlier note") || strings.Contains(frame, "folded") ||
			strings.Index(frame, "The final answer.") > at {
			t.Fatal(frame)
		}
	})
}
