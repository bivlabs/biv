package screen

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/theme"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

func TestLayoutBoundaries(t *testing.T) {
	for _, tc := range []struct {
		w, h, prose, block int
		size               parts.Size
	}{
		{120, 13, 118, 116, parts.Tiny}, {59, 24, 57, 55, parts.Tiny},
		{60, 14, 58, 56, parts.Compact}, {79, 24, 77, 75, parts.Compact},
		{80, 14, 78, 76, parts.Standard}, {119, 24, 117, 115, parts.Standard},
		{120, 14, 88, 112, parts.Wide}, {180, 60, 88, 112, parts.Wide},
	} {
		l := parts.Measure(tc.w, tc.h)
		if l.Size != tc.size || l.Prose != tc.prose || l.Block != tc.block {
			t.Errorf("unexpected layout: %+v", l)
		}
	}
}

func TestTinyGateSurvivesResize(t *testing.T) {
	t.Setenv("BIV_SCREEN", "")
	m := New(Options{Language: "ko"}, nil)
	s := view.State{
		Approvals: map[string]p.Approval{"a": {Display: p.Display{Title: strings.Repeat("긴", 50)}}},
		Questions: map[string]p.Question{"q": {Display: p.Display{Title: "어느 폴더인가요?"}}},
	}
	m.Update(s)
	for _, size := range [][2]int{{52, 12}, {120, 13}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		lines := strings.Split(ansi.Strip(m.View().Content), "\n")
		if len(lines) != 2 || !strings.HasPrefix(lines[0], "! 승인 필요: ") || lines[1] != "Enter 허용 · Esc 취소" || ansi.StringWidth(lines[0]) > size[0] {
			t.Fatalf("approval must take precedence: %q", lines)
		}
	}
	s.Approvals = nil
	m.Update(s)
	if got := ansi.Strip(m.View().Content); got != "? 질문: 어느 폴더인가요?\nEnter 선택 · Esc 건너뛰기" {
		t.Fatal(got)
	}
}

func TestInlineHistoryAcrossReplayAndSnapshot(t *testing.T) {
	t.Setenv("BIV_SCREEN", "")
	m := New(Options{}, func(i p.Item, _ parts.Layout, _ theme.Theme) string { return i.Text })
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	turn := p.Turn{ID: "turn", Items: []p.Item{
		{ID: "a", Turn: "turn", Text: "live words", State: p.ItemRunning},
		{ID: "b", Turn: "turn", Text: "later result", State: p.ItemCompleted},
	}}
	var state view.State
	reset := func() {
		t.Helper()
		if err := state.Reset(p.AttachResult{Mode: p.AttachSnapshot, Incarnation: "one", Snapshot: &p.Snapshot{Running: []p.Turn{turn}}}); err != nil {
			t.Fatal(err)
		}
	}
	reset()
	_, cmd := m.Update(state)
	if cmd == nil || !strings.Contains(m.View().Content, "live words\nlater result") {
		t.Fatal("expected a header print, with the unfinished prefix still live")
	}
	turn.Items[0].State, turn.Items[0].Text = p.ItemCompleted, "first result"
	reset()
	m.Update(state)
	m.Update(state)
	reset()
	m.Update(state)
	if got := strings.Join(m.printQueue, "\n"); got != "first result\nlater result" {
		t.Fatalf("out-of-order, missing or duplicate scrollback: %q", got)
	}
	if strings.Contains(m.View().Content, "result") {
		t.Fatal("printed content remained live")
	}
	if _, cmd = m.Update(scrollbackFlushed{}); cmd == nil {
		t.Fatal("queued items did not print after the header")
	}
	if _, cmd = m.Update(scrollbackFlushed{}); cmd != nil {
		t.Fatal("printed the same items twice")
	}
}
