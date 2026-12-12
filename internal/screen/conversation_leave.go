package screen

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

type leaveSlot struct {
	open   p.ThreadID
	marked bool
}

const leaveBound = 10 * time.Second

type leavePeer interface {
	LeaveThread(context.Context, p.ThreadLeaveParams) (p.ThreadLeaveResult, error)
}

func init() {
	register(feature{name: "conversation-leave", rank: 30, synced: leaveSwitched})
}

func leaveMarked(m *Model, thread p.ThreadID) bool {
	if t, ok := m.live.Threads[thread]; ok {
		return t.RemoveOnLeave
	}
	return thread != "" && m.history.Thread.ID == thread && m.history.Thread.RemoveOnLeave
}

func leaveSwitched(m *Model) tea.Cmd {
	s := slot[leaveSlot](m)
	left, marked := s.open, s.marked
	s.open = m.options.Thread
	s.marked = leaveMarked(m, s.open)
	if left == s.open || left == "" || !marked {
		return nil
	}
	peer, ok := m.threads.(leavePeer)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), leaveBound)
		defer cancel()
		_, _ = peer.LeaveThread(ctx, p.ThreadLeaveParams{Thread: left})
		return nil
	}
}

func leaveQuit(m *Model) {
	thread := m.options.Thread
	peer, ok := m.threads.(leavePeer)
	if !ok || !leaveMarked(m, thread) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), leaveBound)
	defer cancel()
	_, _ = peer.LeaveThread(ctx, p.ThreadLeaveParams{Thread: thread})
}
