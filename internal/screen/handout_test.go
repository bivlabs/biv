package screen

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/items"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

var handoutLines = []string{"Check the login page", "Read the shop guide", "Try the order form"}

func handoutParts(states ...p.ItemState) []p.Item {
	var out []p.Item
	for k, state := range states {
		out = append(out, p.Item{ID: p.ItemID(fmt.Sprintf("turn:%d", k+2)), Turn: "turn", Kind: p.ItemPart, State: state,
			Display: p.Display{Title: handoutLines[k]},
			Detail:  &p.ItemDetail{Output: "found " + handoutLines[k], Part: &p.PartDetail{Started: time.Unix(0, 0).UTC()}}})
	}
	return out
}

func handoutModel(t *testing.T, screen string) *Model {
	t.Helper()
	t.Setenv("BIV_SCREEN", screen)
	m := New(Options{Workspace: t.TempDir(), Clock: func() time.Time { return time.Unix(65, 0).UTC() }}, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return m
}

func handoutWant(m *Model, selected int, rows ...p.Item) string {
	f := m.frame
	f.Spin = m.spin
	s := parts.PartRowsState{Selected: selected, Now: m.now()}
	for _, i := range rows {
		s.Rows = append(s.Rows, parts.PartRow{Line: i.Display.Title, State: handoutStates[i.State], Started: i.Detail.Part.Started})
	}
	return strings.Join(parts.PartRows(f, s), "\n")
}

func TestHandoutBlockKeepsStartOrder(t *testing.T) {
	m := handoutModel(t, "full")
	rows := handoutParts(p.ItemRunning, p.ItemRunning)
	step := p.Item{ID: "turn:3", Turn: "turn", Kind: p.ItemTool, State: p.ItemCompleted, Display: p.Display{Title: "Read file"}}
	rows[1].ID = "turn:4"
	m.Update(checkTurn(true, []p.Item{rows[0], step, rows[1]}))
	r := runs(m)
	if !slices.Equal(r.handouts[rows[0].ID], []p.ItemID{rows[0].ID, rows[1].ID}) ||
		!slices.Equal(m.visible(), []p.ItemID{rows[0].ID, rows[1].ID, step.ID}) {
		t.Fatalf("block %v, focus order %v", r.handouts, m.visible())
	}
	if got := r.line(m, rows[0].ID); got != handoutWant(m, -1, rows...) || r.line(m, rows[1].ID) != "" {
		t.Fatalf("block rows %q", got)
	}
}

func TestHandoutBlockEntersHistoryOnceWithoutFocus(t *testing.T) {
	m := handoutModel(t, "")
	m.printing, m.headerPrinted = true, true
	rows := handoutParts(p.ItemRunning, p.ItemRunning)
	m.Update(checkTurn(true, rows))
	m.focus = rows[1].ID
	if len(m.printQueue) != 0 {
		t.Fatalf("a running block went to history: %q", m.printQueue)
	}
	ended := handoutParts(p.ItemFailed, p.ItemResultUnknown)
	m.Update(checkTurn(false, ended))
	if len(m.printQueue) != 1 || m.printQueue[0] != handoutWant(m, -1, ended...) {
		t.Fatalf("history %q", m.printQueue)
	}
}

func TestHandoutEndedFocusStaysInPlace(t *testing.T) {
	m := handoutModel(t, "full")
	rows := handoutParts(p.ItemCompleted, p.ItemFailed, p.ItemResultUnknown)
	m.Update(checkTurn(false, rows))
	for k := 1; k < len(rows); k++ {
		m.focus = rows[k].ID
		if frame := m.View().Content; !strings.Contains(frame, handoutWant(m, k, rows...)) {
			t.Fatalf("focus on part %d did not highlight its row in place:\n%s", k, ansi.Strip(frame))
		}
	}
}

func TestHandoutBlockFoldsWhenAllDone(t *testing.T) {
	m := handoutModel(t, "full")
	rows := handoutParts(p.ItemCompleted, p.ItemCompleted, p.ItemCompleted)
	m.Update(checkTurn(true, rows))
	line := runs(m).line(m, rows[0].ID)
	if !slices.Equal(m.visible(), []p.ItemID{rows[0].ID}) || strings.Contains(line, "\n") || line != handoutWant(m, -1, rows...) {
		t.Fatalf("focus order %v, summary %q", m.visible(), line)
	}
}

func TestHandoutCtrlOShowsResults(t *testing.T) {
	m := handoutModel(t, "full")
	rows := handoutParts(p.ItemRunning, p.ItemCompleted)
	m.Update(checkTurn(true, rows))
	m.focus = rows[1].ID
	press(m, 'o', true)
	if m.detail == nil || m.detail.item.ID != rows[1].ID || !slices.Equal(m.detail.rows, items.Detail(rows[1], m.frame)) {
		t.Fatalf("part detail %+v", m.detail)
	}
	press(m, 'o', true)
	done := handoutParts(p.ItemCompleted, p.ItemCompleted)
	m.Update(checkTurn(false, done))
	m.focus = done[0].ID
	press(m, 'o', true)
	want := append(append(items.Detail(done[0], m.frame), ""), items.CheckStep(done[1], m.frame)...)
	if m.detail == nil || !slices.Equal(m.detail.rows, want) {
		t.Fatalf("summary detail lost a part: %v", m.detail)
	}
}

func TestHandoutFocusDrawsOnce(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	m := handoutModel(t, "full")
	rows := handoutParts(p.ItemRunning, p.ItemCompleted)
	m.Update(checkTurn(true, rows))
	for _, focus := range []p.ItemID{rows[0].ID, rows[1].ID} {
		m.focus = focus
		frame := strings.Split(ansi.Strip(m.View().Content), "\n")
		marks := slices.IndexFunc(frame, func(row string) bool { return strings.HasPrefix(row, "› ") || strings.HasPrefix(row, "  › ") })
		selected := slices.IndexFunc(frame, func(row string) bool { return strings.Contains(row, "▸ ") })
		if marks >= 0 || selected < 0 {
			t.Fatalf("focus %s drew a second mark or none:\n%s", focus, strings.Join(frame, "\n"))
		}
	}
}

func TestHandoutFrames(t *testing.T) {
	t.Setenv("TZ", "UTC")
	t.Setenv("BIV_MOTION", "off")
	t.Setenv("NO_COLOR", "1")
	for _, lang := range []string{"en", "ko"} {
		for _, stage := range []string{"live", "ended"} {
			t.Setenv("BIV_SCREEN", "full")
			m := New(Options{Language: lang, Workspace: filepath.Join(t.TempDir(), "bookshop"), Clock: func() time.Time { return time.Unix(65, 0).UTC() }}, nil)
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			if stage == "live" {
				rows := handoutParts(p.ItemRunning, p.ItemCompleted, p.ItemRunning)
				m.Update(checkTurn(true, rows))
				m.focus = rows[1].ID
			} else {
				m.Update(checkTurn(false, handoutParts(p.ItemCompleted, p.ItemFailed, p.ItemResultUnknown)))
			}
			rows := strings.Split(ansi.Strip(m.View().Content), "\n")
			for k, l := range rows {
				if ansi.StringWidth(l) > 80 {
					t.Fatalf("row wider than 80: %q", l)
				}
				rows[k] = strings.TrimRight(l, " ")
			}
			checkGolden(t, fmt.Sprintf("handout-%s-%s-80x24", stage, lang), strings.Join(rows, "\n"))
		}
	}
}
