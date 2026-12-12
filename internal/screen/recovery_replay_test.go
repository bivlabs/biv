package screen

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/charmbracelet/x/ansi"
)

func TestRecoveryRecordings(t *testing.T) {
	for _, flow := range []string{"error", "resume"} {
		t.Run(flow, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { replayRecovery(t, flow) })
		})
	}
}

func replayRecovery(t *testing.T, flow string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "core", "protocol", "testdata", "flows", flow+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	m, _ := composeScreen(t)
	peer := &faultPeer{}
	m.peer = peer
	frame := func() string { return ansi.Strip(m.View().Content) }
	var request tea.Cmd
	var resumed, rejected bool
	for line := range bytes.Lines(data) {
		var row struct {
			Conn, Event, Dir string
			Msg              p.Message
		}
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatal(err)
		}
		if row.Conn != "a" {
			continue
		}
		msg := row.Msg
		switch {
		case row.Event == "disconnect":
			m.Update(conn.Event{Disconnected: conn.ErrDisconnected})
			if !strings.Contains(frame(), "Lost the connection to Biv. Reconnecting automatically.") {
				t.Fatal(frame())
			}
		case row.Event == "connect" && m.offline():
			m.Update(conn.Event{Reconnecting: true})
		case row.Dir == "to_engine" && msg.Method == "turn/start":
			var q p.TurnStartParams
			if err := json.Unmarshal(msg.Params, &q); err != nil {
				t.Fatal(err)
			}
			m.Update(tea.PasteMsg{Content: q.Text})
			m.submitKey = q.RequestKey
			request = press(m, tea.KeyEnter, false)
		case row.Dir != "to_screen":
			continue
		case msg.ID == "2":
			var a p.AttachResult
			if err := json.Unmarshal(msg.Result, &a); err != nil {
				t.Fatal(err)
			}
			if a.Snapshot != nil {
				m.options.Thread = a.Snapshot.Threads[0].ID
			}
			m.Update(conn.Event{Attach: &a})
			if a.Mode == p.AttachReplay && (!m.offline() || !strings.Contains(frame(), "No▍")) {
				t.Fatalf("declared recovery before replay: %s", frame())
			}
		case msg.ID == "5" && msg.Error != nil:
			peer.err = msg.Error
			if request == nil {
				t.Fatal("recorded start was not sent")
			}
			m.Update(request())
			if len(peer.start) != 1 || peer.start[0].RequestKey != "index-book-01" || !strings.Contains(frame(), "Connect an account first: type /login.") || strings.Contains(frame(), "-32001") || strings.Contains(frame(), msg.Error.Message) {
				t.Fatal(frame())
			}
			rejected = true
		case msg.Kind() == p.KindNotification:
			m.Update(conn.Event{Notification: &msg})
			if m.state.Seq == 815 {
				if m.offline() || !strings.Contains(frame(), "Reconnected") || strings.Count(frame(), "No typos found.") != 1 || m.activeTurn() != nil {
					t.Fatal(frame())
				}
				resumed = true
			}
		}
	}
	if flow == "error" && (!rejected || m.state.Seq != 73) || flow == "resume" && (!resumed || len(peer.start) != 0 || m.state.Seq != 938 || !strings.Contains(frame(), "Reviewed guide")) {
		t.Fatalf("final %s frame: %s", flow, frame())
	}
}

type faultPeer struct {
	composerPeer
	err error
}

func (c *faultPeer) StartTurn(_ context.Context, q p.TurnStartParams) (p.TurnResult, error) {
	c.start = append(c.start, q)
	return p.TurnResult{}, c.err
}

func TestRetryIsExplicitAndKeepsOriginalMutation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _ := composeScreen(t)
		peer := &faultPeer{err: &p.Error{Code: p.CodeInternal, Message: "private stack trace"}}
		m.peer = peer
		m.Update(tea.PasteMsg{Content: "Check the draft"})
		sendKey(t, m, tea.KeyEnter)
		if !strings.Contains(m.View().Content, "Press Enter to try again") || strings.Contains(m.View().Content, "stack trace") || len(peer.start) != 1 {
			t.Fatal(m.View().Content)
		}
		peer.err = conn.ErrDisconnected
		sendKey(t, m, tea.KeyEnter)
		if len(peer.start) != 2 || peer.start[0].RequestKey == "" || !reflect.DeepEqual(peer.start[0], peer.start[1]) {
			t.Fatalf("manual retry changed request: %+v", peer.start)
		}
		m.Update(conn.Event{Disconnected: peer.err})
		m.Update(conn.Event{Reconnecting: true})
		if press(m, tea.KeyEnter, false) != nil {
			t.Fatal("sent while disconnected")
		}
		m.Update(conn.Event{Attach: &p.AttachResult{Mode: p.AttachSnapshot, Incarnation: "new", Snapshot: &p.Snapshot{}}})
		if press(m, tea.KeyEnter, false) != nil || len(peer.start) != 2 || m.input.text != "Check the draft" {
			t.Fatal("ambiguous start resent or draft lost on reattach")
		}
	})
}

func TestTerminalTurnUsesOnlyEngineRecoveryAdvice(t *testing.T) {
	for _, withItem := range []bool{false, true} {
		m, peer := composeScreen(t)
		d := p.Display{Title: "Work stopped.", Next: "Check the page before continuing."}
		turn := p.Turn{ID: "opaque-run", Thread: m.options.Thread, State: p.TurnFailed, Display: d}
		if withItem {
			turn.Items = []p.Item{{ID: "opaque-item", Turn: turn.ID, Kind: p.ItemError, State: p.ItemFailed, Display: d, Text: "private error stack"}}
		}
		params, err := json.Marshal(p.TurnChanged{Change: p.Change{Seq: 1}, Turn: turn})
		if err != nil {
			t.Fatal(err)
		}
		e := conn.Event{Notification: &p.Message{Method: "turn/completed", Params: params}}
		m.Update(e)
		m.Update(e)
		frame := ansi.Strip(m.View().Content)
		if strings.Count(frame, d.Next) != 1 || strings.Contains(frame, "try again") || strings.Contains(frame, "opaque-") || strings.Contains(frame, "private error") || press(m, tea.KeyEnter, false) != nil || len(peer.start) != 0 {
			t.Fatal(frame)
		}
	}
}
