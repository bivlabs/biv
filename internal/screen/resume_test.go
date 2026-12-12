package screen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/view"
	"github.com/charmbracelet/x/ansi"
)

func openFirst(t *testing.T, m *Model) {
	t.Helper()
	finishKey(t, m, 'r', true)
	finishKey(t, m, tea.KeyEnter, false)
}

func TestResumeScrollbackAfterConversationSwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := historyFixture(t, "en")
		m.frame.Full = false
		m.printing = true
		thread := p.Thread{ID: "a", Title: "Shop notes", Workspace: m.folder}
		turn := p.Turn{ID: "turn", Thread: thread.ID, State: p.TurnCompleted}
		for _, done := range []string{"Read notes", "Updated hours"} {
			turn.Items = append(turn.Items, p.Item{ID: p.ItemID(done), Turn: turn.ID, Kind: p.ItemTool,
				State: p.ItemCompleted, Display: p.Display{Done: done}})
		}
		c.rows = []p.Thread{thread}
		c.history[thread.ID] = p.ThreadReadResult{Thread: thread, Turns: []p.Turn{turn}}
		open := func(want ...string) {
			t.Helper()
			start := len(m.printQueue)
			openFirst(t, m)
			lines := m.printQueue[start:]
			if len(lines) != 1+len(want) || !strings.Contains(ansi.Strip(lines[0]), thread.Title) {
				t.Fatalf("queue=%q", lines)
			}
			for j, done := range want {
				if !strings.Contains(ansi.Strip(lines[j+1]), done) {
					t.Fatalf("queue[%d]=%q, want %q", j+1, lines[j+1], done)
				}
			}
		}
		open("Read notes", "Updated hours")
		finishKey(t, m, 'n', true)
		if m.options.Thread != "fresh" || len(m.printedRow) != 0 {
			t.Fatalf("thread=%q printedRow=%v", m.options.Thread, m.printedRow)
		}
		open("Read notes", "Updated hours")
		open()
	})
}

func TestResumeHistoryAndSelectedLiveItems(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := historyFixture(t, "en")
		thread := c.rows[len(c.rows)-1]
		turn := p.Turn{ID: "first", Thread: thread.ID}
		item := func(id, done string) p.Item {
			return p.Item{ID: p.ItemID(id), Turn: turn.ID, Kind: p.ItemTool, State: p.ItemCompleted, Display: p.Display{Done: done}}
		}
		turn.Items = []p.Item{item("before", "Read notes")}
		c.history[thread.ID] = p.ThreadReadResult{Thread: thread, Turns: []p.Turn{turn}}
		openFirst(t, m)
		if frame := m.View().Content; strings.Contains(frame, "While you were away") || !strings.Contains(frame, "Read notes") {
			t.Fatal(frame)
		}
		finishKey(t, m, 'r', true)
		second := p.Turn{ID: "second", Thread: thread.ID}
		for _, word := range []string{"Wrote", "Checked", "Saved", "Filed"} {
			i := item(word, word)
			i.Turn = second.ID
			second.Items = append(second.Items, i)
		}
		c.history[thread.ID] = p.ThreadReadResult{Thread: thread, Turns: []p.Turn{second, turn}}
		foreign := item("foreign", "Private elsewhere")
		foreign.Turn = "other-turn"
		live := detailState(foreign, second.Items[0])
		live.TurnThreads = map[p.TurnID]p.ThreadID{foreign.Turn: "other", second.ID: thread.ID}
		live.ActiveTurns = map[p.TurnID]p.Turn{second.ID: second}
		live.Questions = map[string]p.Question{"q": {ID: "q", Turn: second.ID, Display: p.Display{Title: "Which day?"}}}
		m.Update(live)
		m.View()
		finishKey(t, m, tea.KeyEnter, false)
		frame := ansi.Strip(m.View().Content)
		summary := "While you were away: Wrote · Checked · Saved · Needs you: Which day?"
		if !strings.Contains(frame, summary+"\n") || strings.Index(frame, summary) > strings.Index(frame, "Read notes") ||
			strings.Contains(frame, "Private elsewhere") || !slices.Equal(m.state.Order, []p.ItemID{"before", "Wrote", "Checked", "Saved", "Filed"}) {
			t.Fatal(frame, m.state.Order)
		}
		m.Update(view.State{})
		if !strings.Contains(m.View().Content, "Read notes") {
			t.Fatal("new snapshot discarded read history")
		}
		openFirst(t, m)
		if strings.Contains(m.View().Content, "While you were away") {
			t.Fatal("already visible work was summarized twice")
		}
	})
}

func TestRecordedResumeThroughPicker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join("..", "..", "core", "protocol", "testdata", "flows", "resume.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		old, c := historyFixture(t, "en")
		var a, b view.State
		var id p.ThreadID
		var finished p.Turn
		var closed bool
		for line := range bytes.Lines(raw) {
			var event struct {
				Conn, Dir, Event string
				Msg              p.Message
			}
			if err := json.Unmarshal(line, &event); err != nil {
				t.Fatal(err)
			}
			if event.Conn == "a" && event.Event == "disconnect" {
				closed = true
			}
			if event.Dir != "to_screen" {
				continue
			}
			state := &a
			if event.Conn == "b" {
				state = &b
			}
			switch msg := event.Msg; {
			case msg.ID == "2":
				var cut p.AttachResult
				if err := json.Unmarshal(msg.Result, &cut); err != nil {
					t.Fatal(err)
				}
				if cut.Mode == p.AttachReplay {
					continue
				}
				if err := state.Reset(cut); err != nil {
					t.Fatal(err)
				}
				if id == "" && event.Conn == "a" {
					thread := cut.Snapshot.Threads[0]
					id = thread.ID
					c.rows = []p.Thread{thread}
					c.history[id] = p.ThreadReadResult{Thread: thread, Turns: cut.Snapshot.Running}
					old.Update(a)
					openFirst(t, old)
				}
			case msg.Kind() == p.KindNotification:
				if err := state.Apply(msg); err != nil {
					t.Fatal(err)
				}
				if event.Conn == "b" && msg.Method == "turn/completed" {
					var n p.TurnChanged
					if err := json.Unmarshal(msg.Params, &n); err != nil {
						t.Fatal(err)
					}
					finished = n.Turn
				}
			default:
				continue
			}
			if event.Conn == "a" && !closed {
				old.Update(a)
				old.View()
			}
		}
		returned := New(Options{Workspace: old.folder, DraftDir: old.options.DraftDir, Clock: old.now, Zone: old.options.Zone}, nil)
		returned.threads = c
		returned.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		returned.Update(a)
		thread := a.Threads[id]
		for _, item := range b.Order {
			finished.Items = append(finished.Items, b.Items[item])
		}
		c.rows = []p.Thread{thread}
		c.history[id] = p.ThreadReadResult{Thread: thread, Turns: []p.Turn{finished}}
		finishKey(t, returned, 'r', true)
		if frame := returned.View().Content; !strings.Contains(frame, "Reviewed guide") || !strings.Contains(frame, "finished") {
			t.Fatal("missing final recorded title or state", frame)
		}
		finishKey(t, returned, tea.KeyEnter, false)
		frame := ansi.Strip(returned.View().Content)
		if !strings.Contains(frame, "While you were away: No typos found.\n") || strings.Count(frame, "No typos found.") != 2 {
			t.Fatal(frame)
		}
		openFirst(t, returned)
		if strings.Contains(returned.View().Content, "While you were away") {
			t.Fatal("return advanced the wrong cursor")
		}
	})
}
