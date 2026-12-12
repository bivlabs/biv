package screen

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/screen/view"
)

const leaveMarkedID = p.ThreadID("hidden-0")

type leaveSeenPeer struct {
	*historyPeer
	left []p.ThreadID
}

func (c *leaveSeenPeer) LeaveThread(_ context.Context, q p.ThreadLeaveParams) (p.ThreadLeaveResult, error) {
	c.left = append(c.left, q.Thread)
	return p.ThreadLeaveResult{Removed: true}, nil
}

func leaveScreen(t *testing.T) (*Model, *leaveSeenPeer) {
	t.Helper()
	m, c := historyFixture(t, "en")
	peer := &leaveSeenPeer{historyPeer: c}
	m.threads = peer
	var threads []p.Thread
	for _, row := range c.rows {
		row.RemoveOnLeave = row.ID == leaveMarkedID
		threads = append(threads, row)
	}
	var s view.State
	if err := s.Reset(p.AttachResult{Mode: p.AttachSnapshot, Seq: 9, Incarnation: "one", Snapshot: &p.Snapshot{Threads: threads}}); err != nil {
		t.Fatal(err)
	}
	m.Update(s)
	return m, peer
}

func leaveRun(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	if batch, ok := cmd().(tea.BatchMsg); ok {
		for _, c := range batch {
			leaveRun(c)
		}
	}
}

func leaveGo(m *Model, thread p.ThreadID) {
	action := "open"
	if thread == "" {
		action = "/new"
	}
	_, next := m.Update(conversationCall(m, action, thread)())
	leaveRun(next)
}

func leaveNotify(t *testing.T, m *Model, method string, payload any) {
	t.Helper()
	params, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	msg := p.Message{JSONRPC: "2.0", Method: method, Params: params}
	connectionEvent(m, conn.Event{Notification: &msg})
}

func TestLeaveToldOnlyWhenTheMarkedConversationIsLeft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, peer := leaveScreen(t)
		for _, step := range []struct {
			open p.ThreadID
			left []p.ThreadID
		}{
			{leaveMarkedID, nil},
			{"hidden-1", []p.ThreadID{leaveMarkedID}},
			{"hidden-2", []p.ThreadID{leaveMarkedID}},
			{leaveMarkedID, []p.ThreadID{leaveMarkedID}},
			{"", []p.ThreadID{leaveMarkedID, leaveMarkedID}},
		} {
			leaveGo(m, step.open)
			if !slices.Equal(peer.left, step.left) {
				t.Fatalf("after opening %q: left %v", step.open, peer.left)
			}
		}
		leaveQuit(m)
		if len(peer.left) != 2 {
			t.Fatalf("closing on an unmarked conversation left %v", peer.left)
		}
		leaveGo(m, leaveMarkedID)
		leaveQuit(m)
		if !slices.Equal(peer.left, []p.ThreadID{leaveMarkedID, leaveMarkedID, leaveMarkedID}) {
			t.Fatalf("closing on the marked conversation: left %v", peer.left)
		}
	})
}

func TestLeaveFrameFollowsTheMark(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _ := leaveScreen(t)
		shows := func() bool { m.View(); return m.frame.NotKept }
		leaveGo(m, "hidden-1")
		if shows() {
			t.Fatal("an unmarked conversation shows the mark")
		}
		marked := m.live.Threads["hidden-1"]
		leaveNotify(t, m, "turn/started", p.TurnChanged{Change: p.Change{Seq: 10}, Turn: p.Turn{ID: "t1", Thread: "hidden-1", State: p.TurnRunning}})
		marked.RemoveOnLeave = true
		leaveNotify(t, m, "thread/updated", p.ThreadUpdated{Change: p.Change{Seq: 11}, Thread: marked})
		if m.activeTurn() == nil || !shows() {
			t.Fatalf("marked during a running turn: turn %v, shows %v", m.activeTurn() != nil, shows())
		}
		marked.RemoveOnLeave = false
		leaveNotify(t, m, "thread/updated", p.ThreadUpdated{Change: p.Change{Seq: 12}, Thread: marked})
		if shows() {
			t.Fatal("unmarked, still shows the mark")
		}
		for _, step := range []struct {
			open  p.ThreadID
			shows bool
		}{{leaveMarkedID, true}, {"hidden-2", false}, {leaveMarkedID, true}} {
			leaveGo(m, step.open)
			if shows() != step.shows {
				t.Fatalf("on %s: shows %v", step.open, !step.shows)
			}
		}
	})
}

func TestLeaveRereadsAMarkedConversationAfterALostLink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, peer := leaveScreen(t)
		for _, open := range []p.ThreadID{leaveMarkedID, "hidden-1"} {
			leaveGo(m, open)
			before := len(peer.read)
			m.link = lost
			a := &p.AttachResult{Mode: p.AttachReplay, From: m.live.Seq, Seq: m.live.Seq, Incarnation: m.live.Incarnation}
			_, cmd := connectionEvent(m, conn.Event{Attach: a})
			leaveRun(cmd)
			reread := slices.Contains(peer.read[before:], open)
			if reread != (open == leaveMarkedID) {
				t.Fatalf("%s: reread %v", open, reread)
			}
		}
	})
}

func TestLeaveKeepsAMarkedConversationOutOfLearning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := &memoryLearnCalls{}
		m, _ := memoryLearnModel(t, memoryLearnFirst, calls.extract)
		m.live.Threads = map[p.ThreadID]p.Thread{memoryLearnFirst: {ID: memoryLearnFirst, RemoveOnLeave: true}}
		m.options.Thread = memoryLearnSecond
		memoryLearnDrive(m, memoryLearnSwitched(m))
		m.options.Thread = memoryLearnThird
		memoryLearnDrive(m, memoryLearnSwitched(m))
		if len(calls.got) != 1 || calls.got[0].thread != memoryLearnSecond {
			t.Fatalf("learned from %v", calls.got)
		}
	})
}
