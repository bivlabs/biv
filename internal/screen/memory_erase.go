package screen

import (
	"context"
	"errors"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

type erasePeer interface {
	MemoryEraseAvailable() bool
	PreviewErase(context.Context, p.MemoryControlRef) (p.MemoryErasePreview, []p.MemoryControlNote, error)
	ConfirmErase(context.Context, string) (p.MemoryEraseOutcome, error)
}

type eraseFlow struct {
	incarnation      string
	loading, sending bool
	state            parts.MemoryEraseState
}

type eraseSlot struct {
	peer erasePeer
	flow *eraseFlow
	turn p.TurnID
}

func init() {
	register(feature{
		name: "memory-erase", rank: 20,
		synced:    syncErase,
		message:   eraseMessage,
		submitted: eraseOpen,
		deadline:  eraseRemaining,
		cardOpen:  func(m *Model) bool { return eraseState(m).flow != nil },
		cardKey:   eraseKey,
		card:      eraseCard,
		footer:    eraseFooter,
	})
}

func eraseState(m *Model) *eraseSlot {
	s := slot[eraseSlot](m)
	if s.peer == nil && m.options.Connection != nil {
		s.peer = m.options.Connection
	}
	return s
}

func erasePreviewStopped(m *Model, turn p.TurnID) bool {
	return turn == eraseState(m).turn
}

func eraseMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	r, ok := msg.(eraseReply)
	if !ok {
		return false, nil
	}
	return true, eraseReplied(m, r)
}

type eraseReply struct {
	flow    *eraseFlow
	confirm bool
	preview p.MemoryErasePreview
	notes   []p.MemoryControlNote
	outcome p.MemoryEraseOutcome
	err     error
}

func (f *eraseFlow) expired(now time.Time) bool {
	at := f.state.Preview.ExpiresAt
	return !at.IsZero() && !now.Before(at)
}

func eraseOpen(m *Model, r submitResult) tea.Cmd {
	s := eraseState(m)
	scope, peer := r.result.MemoryErase, s.peer
	if r.err != nil || r.start == nil || scope == "" || r.result.Turn.ID == "" || s.flow != nil ||
		r.incarnation != m.state.Incarnation || peer == nil || !peer.MemoryEraseAvailable() {
		return nil
	}
	f := &eraseFlow{incarnation: r.incarnation, loading: true, state: parts.MemoryEraseState{Scope: scope, Selected: 1}}
	s.flow, s.turn = f, r.result.Turn.ID
	m.closeDetail()
	m.notice = m.frame.Copy.MemoryErase.Preparing
	ref := p.MemoryControlRef{Turn: r.result.Turn.ID, Scope: scope}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		preview, notes, err := peer.PreviewErase(ctx, ref)
		return eraseReply{flow: f, preview: preview, notes: notes, err: err}
	}
}

func eraseReplied(m *Model, r eraseReply) tea.Cmd {
	f := eraseState(m).flow
	if f == nil || f != r.flow {
		return nil
	}
	c := m.frame.Copy.MemoryErase
	if r.confirm {
		f.sending = false
		f.state.Phase, f.state.Outcome = parts.MemoryEraseOutcomePhase, r.outcome
		if r.err != nil {
			f.state.Outcome = p.MemoryEraseOutcome{Remaining: f.state.Preview.Keys, Stopped: eraseStop(r.err, f.expired(m.now()))}
		}
		return nil
	}
	var fault *p.Error
	switch {
	case errors.As(r.err, &fault) && fault.Data != nil && fault.Data.Kind == p.ErrNotFound:
		closeErase(m, c.NothingToErase)
	case r.err != nil:
		closeErase(m, c.Unavailable)
	default:
		f.loading = false
		f.state.Preview, f.state.Notes = r.preview, r.notes
		m.notice = ""
		return m.elapsedTick()
	}
	return nil
}

func eraseStop(err error, expired bool) string {
	var fault *p.Error
	switch {
	case expired:
		return "expired"
	case !errors.As(err, &fault):
		return "unconfirmed"
	case fault.Data == nil:
		if fault.Code == p.CodeBiv {
			return "unconfirmed"
		}
		return ""
	case fault.Data.Kind == p.ErrConflict:
		return "scope_changed"
	case fault.Data.Kind == p.ErrRefused:
		return "unconfirmed"
	default:
		return ""
	}
}

func closeErase(m *Model, notice string) {
	eraseState(m).flow = nil
	m.notice = notice
}

func eraseKey(m *Model, k tea.KeyPressMsg) tea.Cmd {
	s := eraseState(m)
	f, key := s.flow, k.String()
	if f.loading || f.sending || k.IsRepeat && (key == "enter" || key == "esc") {
		return nil
	}
	state, kept := &f.state, m.frame.Copy.MemoryErase.Kept
	switch {
	case state.Phase == parts.MemoryEraseOutcomePhase:
		if key == "enter" || key == "esc" {
			closeErase(m, "")
		}
	case f.expired(m.now()):
		if key == "enter" || key == "esc" {
			closeErase(m, kept)
		}
	case state.Phase == parts.MemoryEraseArmedPhase:
		switch key {
		case "enter":
			f.sending = true
			return confirmErase(s.peer, f)
		case "esc":
			state.Phase, state.Selected = parts.MemoryErasePreviewPhase, 1
		}
	default:
		switch key {
		case "up":
			state.Selected = 0
		case "down":
			state.Selected = 1
		case "enter":
			if state.Selected == 0 {
				state.Phase = parts.MemoryEraseArmedPhase
			} else {
				closeErase(m, kept)
			}
		case "esc":
			closeErase(m, kept)
		}
	}
	return nil
}

func confirmErase(peer erasePeer, f *eraseFlow) tea.Cmd {
	sha := f.state.Preview.SHA256
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		out, err := peer.ConfirmErase(ctx, sha)
		return eraseReply{flow: f, confirm: true, outcome: out, err: err}
	}
}

func syncErase(m *Model) tea.Cmd {
	s := eraseState(m)
	if f := s.flow; f != nil && (m.offline() || f.incarnation != m.state.Incarnation) {
		if f.loading {
			m.notice = ""
		}
		s.flow = nil
	}
	return nil
}

func eraseCard(m *Model, height int) []string {
	f := eraseState(m).flow
	if f.loading {
		return nil
	}
	s := f.state
	s.Now = m.now()
	rows, _ := m.frame.MemoryEraseCard(s, height)
	return rows
}

func eraseFooter(m *Model, f parts.Frame, now time.Time) (string, bool) {
	flow := eraseState(m).flow
	if flow == nil || flow.loading {
		return "", false
	}
	s := flow.state
	s.Now = now
	return f.MemoryEraseFooter(s, now), true
}

func eraseRemaining(m *Model) time.Duration {
	f := eraseState(m).flow
	if f == nil || f.loading || f.state.Phase == parts.MemoryEraseOutcomePhase || f.state.Preview.ExpiresAt.IsZero() {
		return 0
	}
	return f.state.Preview.ExpiresAt.Sub(m.now())
}
