package screen

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
)

type fitPeer interface {
	Initialized() p.InitializeResult
	FitProcesses(context.Context, p.ProcessFitParams) error
}

type fitState struct {
	peer        fitPeer
	sent        p.ProcessFitParams
	incarnation string
	pending     bool
}

type fitReply struct{}

func init() {
	register(feature{name: "fit", synced: fitSend, message: fitMessage,
		submitted: func(m *Model, _ submitResult) tea.Cmd { return fitSend(m) }})
}

func fitWanted(m *Model) (p.ProcessFitParams, bool) {
	f := m.frame
	if m.options.Thread == "" || f.Width < 1 || f.Height < 1 {
		return p.ProcessFitParams{}, false
	}
	cols := min(max(min(f.Prose, f.Block)-2, 1), 500)
	return p.ProcessFitParams{Thread: m.options.Thread, Cols: cols, Rows: min(f.Height, 200)}, true
}

func fitSend(m *Model) tea.Cmd {
	s := slot[fitState](m)
	if s.peer == nil && m.options.Connection != nil {
		s.peer = m.options.Connection
	}
	if s.peer == nil || s.pending {
		return nil
	}
	hello := s.peer.Initialized()
	want, ok := fitWanted(m)
	if !ok || want == s.sent && hello.Incarnation == s.incarnation {
		return nil
	}
	s.pending, s.sent, s.incarnation = true, want, hello.Incarnation
	peer := s.peer
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = peer.FitProcesses(ctx, want)
		return fitReply{}
	}
}

func fitMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	if _, ok := msg.(fitReply); !ok {
		return false, nil
	}
	slot[fitState](m).pending = false
	return true, fitSend(m)
}
