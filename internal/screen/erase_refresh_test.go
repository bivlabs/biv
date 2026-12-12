package screen

import (
	"slices"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
)

func eraseRefreshReply(cmd tea.Cmd) (conversationReply, bool) {
	if cmd == nil {
		return conversationReply{}, false
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			if r, ok := eraseRefreshReply(c); ok {
				return r, true
			}
		}
	case conversationReply:
		return msg, true
	}
	return conversationReply{}, false
}

func TestEraseRefreshRereadsTheOpenConversationAfterASnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c := historyFixture(t, "en")
		thread := p.Thread{ID: "kept", Workspace: m.options.Workspace}
		said := func(text string) p.ThreadReadResult {
			return p.ThreadReadResult{Thread: thread, Turns: []p.Turn{{ID: "t1", Thread: thread.ID, State: p.TurnCompleted,
				Items: []p.Item{{ID: "said", Turn: "t1", Kind: p.ItemMessage, State: p.ItemCompleted, Text: text}}}}}
		}
		attachHistory(m, said("Compose the invoice"))
		masked := "******* the invoice"
		c.history[thread.ID] = said(masked)
		m.Update(conn.Event{Disconnected: conn.ErrDisconnected})
		_, cmd := m.Update(conn.Event{Attach: &p.AttachResult{Mode: p.AttachSnapshot, Seq: 1, Incarnation: "after", Snapshot: &p.Snapshot{}}})
		reply, ok := eraseRefreshReply(cmd)
		if !ok {
			t.Fatal("the reattach did not read the open conversation again")
		}
		m.Update(reply)
		if got := m.state.Items["said"].Text; got != masked || m.history.Turns[0].Items[0].Text != masked || !slices.Equal(c.read, []p.ThreadID{thread.ID}) {
			t.Fatalf("drawn %q, history %+v, reads %v", got, m.history.Turns, c.read)
		}
	})
}
