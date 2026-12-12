package screen

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
)

type undoBox struct {
	text string
	pos  int
}

func undoType(m *Model, s string) {
	for _, r := range s {
		k := tea.KeyPressMsg{Code: r, Text: string(r)}
		if r == ' ' {
			k.Code = tea.KeySpace
		}
		m.Update(k)
	}
}

func undoKey(m *Model, code rune, mod tea.KeyMod, repeat bool) {
	m.Update(tea.KeyPressMsg{Code: code, Mod: mod, IsRepeat: repeat})
}

func undoPress(m *Model) { undoKey(m, 'z', tea.ModCtrl, false) }

func undoStored(t *testing.T, m *Model) string {
	t.Helper()
	data, err := os.ReadFile(m.draftPath)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func undoCheck(t *testing.T, m *Model, step int, want undoBox) {
	t.Helper()
	if m.input.text != want.text || m.input.pos != want.pos {
		t.Fatalf("after Ctrl+Z %d: box %q caret %d; want %q caret %d", step, m.input.text, m.input.pos, want.text, want.pos)
	}
	if got := undoStored(t, m); got != want.text {
		t.Fatalf("after Ctrl+Z %d: stored draft %q; want %q", step, got, want.text)
	}
}

func TestUndoStepsInTheMessageBox(t *testing.T) {
	for _, tc := range []struct {
		name string
		keys func(*Model)
		want []undoBox
	}{
		{"words", func(m *Model) { undoType(m, "one two three") },
			[]undoBox{{"one two ", 8}, {"one ", 4}, {"", 0}, {"", 0}}},
		{"line break", func(m *Model) {
			undoType(m, "one")
			undoKey(m, tea.KeyEnter, tea.ModShift, false)
			undoType(m, "two")
		}, []undoBox{{"one\n", 4}, {"one", 3}, {"", 0}}},
		{"korean and emoji", func(m *Model) {
			undoType(m, "안녕 ")
			m.Update(tea.KeyPressMsg{Text: "👩‍💻", Code: tea.KeyExtended})
		}, []undoBox{{"안녕 ", 7}, {"", 0}}},
		{"backspace held", func(m *Model) {
			undoType(m, "hello")
			undoKey(m, tea.KeyBackspace, 0, false)
			undoKey(m, tea.KeyBackspace, 0, true)
			undoKey(m, tea.KeyBackspace, 0, true)
		}, []undoBox{{"hello", 5}, {"", 0}}},
		{"delete held", func(m *Model) {
			undoType(m, "abcd")
			undoKey(m, tea.KeyHome, 0, false)
			undoKey(m, tea.KeyDelete, 0, false)
			undoKey(m, tea.KeyDelete, 0, true)
		}, []undoBox{{"abcd", 0}, {"", 0}}},
		{"word deletion", func(m *Model) {
			undoType(m, "one two")
			undoKey(m, 'w', tea.ModCtrl, false)
		}, []undoBox{{"one two", 7}, {"one ", 4}, {"", 0}}},
		{"line deletion", func(m *Model) {
			undoType(m, "ab")
			undoKey(m, 'u', tea.ModCtrl, false)
			undoType(m, "cd")
			undoKey(m, tea.KeyHome, 0, false)
			undoKey(m, 'k', tea.ModCtrl, false)
		}, []undoBox{{"cd", 0}, {"", 0}, {"ab", 2}, {"", 0}}},
		{"paste", func(m *Model) {
			undoType(m, "a")
			m.Update(tea.PasteMsg{Content: "pasted words"})
		}, []undoBox{{"a", 1}, {"", 0}}},
		{"clipboard text", func(m *Model) {
			m.readClipboard = func(context.Context) ([]byte, string, error) { return nil, "from clipboard", nil }
			undoType(m, "a")
			m.Update(press(m, 'v', true)())
		}, []undoBox{{"a", 1}, {"", 0}}},
		{"slash command cleared", func(m *Model) {
			undoType(m, "/he")
			undoKey(m, tea.KeyEscape, 0, false)
		}, []undoBox{{"/he", 3}, {"", 0}}},
		{"nothing to take back", func(*Model) {}, []undoBox{{"", 0}, {"", 0}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := composeScreen(t)
			tc.keys(m)
			for i, want := range tc.want {
				undoPress(m)
				undoCheck(t, m, i+1, want)
			}
		})
	}
}

func TestUndoBringsBackAClearedDraftWithItsPicture(t *testing.T) {
	m, _ := composeScreen(t)
	m.readClipboard = func(context.Context) ([]byte, string, error) { return []byte("png"), "", nil }
	m.Update(press(m, 'v', true)())
	undoType(m, "hi")
	if len(m.images) != 1 {
		t.Fatalf("pictures before Esc: %d", len(m.images))
	}
	picture := m.images[0].key
	undoKey(m, tea.KeyEscape, 0, false)
	if m.input.text != "" || len(m.images) != 0 {
		t.Fatalf("Esc left %q with %d pictures", m.input.text, len(m.images))
	}
	for i, want := range []struct {
		box      undoBox
		pictures int
	}{{undoBox{"hi", 2}, 1}, {undoBox{"", 0}, 1}, {undoBox{"", 0}, 0}} {
		undoPress(m)
		undoCheck(t, m, i+1, want.box)
		if len(m.images) != want.pictures || want.pictures == 1 && (m.images[0].key != picture || string(m.images[0].data) != "png") {
			t.Fatalf("pictures after Ctrl+Z %d: %+v", i+1, m.images)
		}
	}
}

func TestUndoKeepsTheNewestHundredSteps(t *testing.T) {
	m, _ := composeScreen(t)
	for range undoLimit + 5 {
		m.Update(tea.PasteMsg{Content: "x"})
	}
	for range undoLimit {
		undoPress(m)
	}
	undoCheck(t, m, undoLimit, undoBox{"xxxxx", 5})
	undoPress(m)
	undoCheck(t, m, undoLimit+1, undoBox{"xxxxx", 5})
}

func TestUndoHistoryEndsWhenTheBoxChangesWithoutAnEdit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Model)
		want   []undoBox
	}{
		{"request sent", func(m *Model) {
			undoType(m, "one two")
			m.Update(press(m, tea.KeyEnter, false)())
		}, []undoBox{{"", 0}, {"", 0}}},
		{"request sent, then a paste", func(m *Model) {
			undoType(m, "one two")
			m.Update(press(m, tea.KeyEnter, false)())
			m.Update(tea.PasteMsg{Content: "p"})
		}, []undoBox{{"p", 1}, {"", 0}, {"", 0}}},
		{"saved request taken back", func(m *Model) {
			undoType(m, "abc")
			for range 3 {
				undoKey(m, tea.KeyBackspace, 0, false)
			}
			openList(m).items = []nextItem{{text: "saved"}}
			undoKey(m, tea.KeyTab, 0, false)
		}, []undoBox{{"saved", 5}, {"saved", 5}}},
		{"conversation switch", func(m *Model) {
			undoType(m, "abc")
			for range 3 {
				undoKey(m, tea.KeyBackspace, 0, false)
			}
			attachHistory(m, p.ThreadReadResult{Thread: p.Thread{ID: "undo-other", Workspace: m.options.Workspace}})
		}, []undoBox{{"", 0}, {"", 0}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, _ := composeScreen(t)
				tc.change(m)
				undoCheck(t, m, 0, tc.want[0])
				for i, want := range tc.want[1:] {
					undoPress(m)
					undoCheck(t, m, i+1, want)
				}
			})
		})
	}
}

func TestUndoHistoryEndsWhenGoingBackFillsTheBox(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, _ := goBackScreen(t, goBackTurns())
		undoType(m, "abc")
		for range 3 {
			undoKey(m, tea.KeyBackspace, 0, false)
		}
		pickRow(t, m, 1)
		want := undoBox{goBackWords[2], len(goBackWords[2])}
		if m.options.Thread != "fork" {
			t.Fatalf("went back to %q", m.options.Thread)
		}
		undoCheck(t, m, 0, want)
		m.Update(tea.PasteMsg{Content: " now"})
		for i := range 2 {
			undoPress(m)
			undoCheck(t, m, i+1, want)
		}
	})
}

func TestUndoLeavesTheBoxAloneUnderAQuestionCard(t *testing.T) {
	m, _ := composeScreen(t)
	undoType(m, "keep")
	undoKey(m, tea.KeyBackspace, 0, false)
	q := p.Question{ID: "q", Turn: "t", AllowText: true, Display: p.Display{Title: "?"}}
	m.Update(view.State{
		ActiveTurns: map[p.TurnID]p.Turn{"t": {ID: "t", Thread: m.options.Thread}},
		Questions:   map[string]p.Question{q.ID: q},
	})
	if g := m.gates.front(); g == nil || g.q == nil || m.composerFocused() {
		t.Fatal("the question card is not in front of the box")
	}
	undoPress(m)
	undoCheck(t, m, 1, undoBox{"kee", 3})
	if g := m.gates.front(); g == nil || strings.Contains(g.text.text, "z") {
		t.Fatal("Ctrl+Z reached the card as text")
	}
}
