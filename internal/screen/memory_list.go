package screen

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

type memoryListPeer interface {
	MemoryEraseAvailable() bool
	StopTurn(context.Context, p.TurnStopParams) (p.TurnResult, error)
	ListRemembered(context.Context, p.MemoryControlRef) ([]p.MemoryControlNote, error)
	ForgetNote(context.Context, p.MemoryControlForget) (p.MemoryControlNote, error)
	RestoreNote(context.Context, p.MemoryControlForget) (p.MemoryControlNote, error)
	KeepNote(context.Context, p.MemoryControlForget) (p.MemoryControlNote, error)
}

type memoryList struct {
	incarnation string
	ref         p.MemoryControlRef
	notes       []p.MemoryControlNote
	state       parts.MemoryListState
	busy        bool
}

type memoryListSlot struct {
	peer memoryListPeer
	view *memoryList
	turn p.TurnID
}

func init() {
	register(feature{
		name: "memory-list", rank: 30,
		synced:    syncMemoryList,
		message:   memoryListMessage,
		submitted: memoryListOpen,
		viewOpen:  func(m *Model) bool { return memoryListState(m).view != nil },
		viewKey:   memoryListKey,
		viewFrame: memoryListFrame,
		closeView: func(m *Model) { memoryListState(m).view = nil },
	})
}

func memoryListState(m *Model) *memoryListSlot {
	s := slot[memoryListSlot](m)
	if s.peer == nil && m.options.Connection != nil {
		s.peer = m.options.Connection
	}
	return s
}

func memoryListStopped(m *Model, turn p.TurnID) bool {
	return turn == memoryListState(m).turn
}

type memoryListRead struct {
	view    *memoryList
	notes   []p.MemoryControlNote
	err     error
	stopErr error
}

type memoryListActed struct {
	view    *memoryList
	key     p.MemoryControlKey
	restore bool
	keep    bool
	note    p.MemoryControlNote
	err     error
}

func memoryListMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	switch r := msg.(type) {
	case memoryListRead:
		return true, memoryListReplied(m, r)
	case memoryListActed:
		return true, memoryListActionDone(m, r)
	}
	return false, nil
}

func memoryListOpen(m *Model, r submitResult) tea.Cmd {
	s := memoryListState(m)
	scope, peer := r.result.MemoryList, s.peer
	if r.err != nil || r.start == nil || scope == "" || r.result.Turn.ID == "" || s.view != nil || eraseState(m).flow != nil ||
		m.offline() || r.incarnation != m.state.Incarnation || peer == nil || !peer.MemoryEraseAvailable() {
		return nil
	}
	v := &memoryList{incarnation: r.incarnation, ref: p.MemoryControlRef{Turn: r.result.Turn.ID, Scope: scope},
		state: parts.MemoryListState{Loading: true}}
	s.view, s.turn = v, v.ref.Turn
	m.closeDetail()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, stopErr := peer.StopTurn(ctx, p.TurnStopParams{Turn: v.ref.Turn, RequestKey: rand.Text()})
		notes, err := peer.ListRemembered(ctx, v.ref)
		return memoryListRead{view: v, notes: notes, err: err, stopErr: stopErr}
	}
}

func readMemoryList(peer memoryListPeer, v *memoryList) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		notes, err := peer.ListRemembered(ctx, v.ref)
		return memoryListRead{view: v, notes: notes, err: err}
	}
}

func memoryListReplied(m *Model, r memoryListRead) tea.Cmd {
	s := memoryListState(m)
	if r.stopErr != nil {
		m.notice = m.frame.Copy.StopFailed
	}
	v := s.view
	if v == nil || v != r.view {
		return nil
	}
	if r.err != nil {
		s.view = nil
		m.notice = m.frame.Copy.MemoryList.UnavailableNote
		return nil
	}
	st := &v.state
	var selected p.MemoryControlKey
	if st.Selected < len(v.notes) {
		selected = v.notes[st.Selected].MemoryControlKey
	}
	v.notes = keepRowOrder(v.notes, r.notes)
	if i := slices.IndexFunc(v.notes, func(n p.MemoryControlNote) bool { return n.MemoryControlKey == selected }); i >= 0 {
		st.Selected = i
	} else {
		st.Selected, st.Action = max(0, min(st.Selected, len(v.notes)-1)), 0
	}
	st.Loading, v.busy = false, false
	st.Rows = memoryRows(v.notes)
	if st.Action > 0 && st.Action > parts.MemoryRowActionCount(st.Rows[st.Selected]) {
		st.Action = 0
	}
	keepMemoryRowVisible(m, v)
	return nil
}

func keepRowOrder(shown, read []p.MemoryControlNote) []p.MemoryControlNote {
	fresh := make(map[p.MemoryControlKey]p.MemoryControlNote, len(read))
	for _, n := range read {
		fresh[n.MemoryControlKey] = n
	}
	out := make([]p.MemoryControlNote, 0, len(read))
	for _, n := range shown {
		if f, ok := fresh[n.MemoryControlKey]; ok {
			out = append(out, f)
			delete(fresh, n.MemoryControlKey)
		}
	}
	for i, n := range read {
		if _, added := fresh[n.MemoryControlKey]; !added {
			continue
		}
		at := 0
		for _, before := range slices.Backward(read[:i]) {
			if k := slices.IndexFunc(out, func(o p.MemoryControlNote) bool { return o.MemoryControlKey == before.MemoryControlKey }); k >= 0 {
				at = k + 1
				break
			}
		}
		out = slices.Insert(out, at, n)
	}
	return out
}

func memoryRows(notes []p.MemoryControlNote) []parts.MemoryRow {
	rows := make([]parts.MemoryRow, len(notes))
	for i, n := range notes {
		rows[i] = parts.MemoryRow{Text: n.Content, Origin: n.Origin, Scope: n.Scope, Evidence: n.Evidence,
			Always: !n.OnDemand, Stale: n.Outdated != "", StaleReason: n.Outdated, StaleNewer: n.Newer, StaleFile: n.File, Forgotten: n.Forgotten}
		if n.Since != nil {
			rows[i].Since = *n.Since
		}
	}
	return rows
}

func memoryListKey(m *Model, k tea.KeyPressMsg) tea.Cmd {
	s := memoryListState(m)
	v, key := s.view, k.String()
	if k.IsRepeat && (key == "enter" || key == "esc") {
		return nil
	}
	st := &v.state
	if st.Action > 0 {
		count := parts.MemoryRowActionCount(st.Rows[st.Selected])
		switch key {
		case "left":
			st.Action = max(1, st.Action-1)
		case "right":
			st.Action = min(count, st.Action+1)
		case "tab":
			st.Action = st.Action%count + 1
		case "esc":
			st.Action = 0
		case "enter":
			return runMemoryAction(m, s, v)
		}
		keepMemoryRowVisible(m, v)
		return nil
	}
	switch key {
	case "esc":
		s.view = nil
		return m.commitFinished()
	case "enter":
		if !st.Loading && len(st.Rows) > 0 {
			st.Action = 1
		}
	case "up", "down", "pgup", "pgdown", "home", "end":
		moveMemoryRow(m, v, key)
	}
	keepMemoryRowVisible(m, v)
	return nil
}

func moveMemoryRow(m *Model, v *memoryList, key string) {
	st := &v.state
	last := len(st.Rows) - 1
	if last < 0 {
		return
	}
	_, page := m.frame.MemoryListVisible(memoryListShown(m, v), exitNotice(m))
	page = max(1, page)
	switch key {
	case "up":
		st.Selected--
	case "down":
		st.Selected++
	case "pgup":
		st.Selected -= page
	case "pgdown":
		st.Selected += page
	case "home":
		st.Selected = 0
	case "end":
		st.Selected = last
	}
	st.Selected = max(0, min(last, st.Selected))
	st.Notice = ""
}

func keepMemoryRowVisible(m *Model, v *memoryList) {
	v.state.Top, _ = m.frame.MemoryListVisible(memoryListShown(m, v), exitNotice(m))
}

func runMemoryAction(m *Model, s *memoryListSlot, v *memoryList) tea.Cmd {
	n := v.notes[v.state.Selected]
	if v.busy {
		return nil
	}
	if !n.Forgotten && v.state.Action == 1 {
		s.view = nil
		m.notice = m.frame.Copy.MemoryList.ChangeNotice
		return m.commitFinished()
	}
	v.busy = true
	peer, restore, keep := s.peer, n.Forgotten, !n.Forgotten && v.state.Action == 3
	q := p.MemoryControlForget{MemoryControlRef: p.MemoryControlRef{Turn: v.ref.Turn, Scope: n.Scope}, ID: n.ID, ExpectedRevision: n.Revision}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		call := peer.ForgetNote
		switch {
		case restore:
			call = peer.RestoreNote
		case keep:
			call = peer.KeepNote
		}
		note, err := call(ctx, q)
		return memoryListActed{view: v, key: n.MemoryControlKey, restore: restore, keep: keep, note: note, err: err}
	}
}

func memoryListActionDone(m *Model, r memoryListActed) tea.Cmd {
	s := memoryListState(m)
	v := s.view
	if v == nil || v != r.view {
		return nil
	}
	st, c := &v.state, m.frame.Copy.MemoryList
	st.Action = 0
	switch i := slices.IndexFunc(v.notes, func(n p.MemoryControlNote) bool { return n.MemoryControlKey == r.key }); {
	case r.err != nil:
		st.Notice = memoryActionFailed(m, r.err)
	case i >= 0:
		n := &v.notes[i]
		n.Revision, n.Forgotten = r.note.Revision, r.note.Forgotten
		n.Outdated, n.Newer, n.File = r.note.Outdated, r.note.Newer, r.note.File
		if r.note.Content != "" {
			n.Content = r.note.Content
		}
		st.Rows = memoryRows(v.notes)
		fallthrough
	default:
		switch {
		case r.keep:
			st.Notice = c.KeptNotice
		case r.restore:
			st.Notice = c.BroughtBackSummary(r.note.Affected)
		default:
			st.Notice = c.ForgotSummary(r.note.Affected)
		}
	}
	keepMemoryRowVisible(m, v)
	return readMemoryList(s.peer, v)
}

func memoryActionFailed(m *Model, err error) string {
	var fault *p.Error
	if errors.As(err, &fault) && fault.Data != nil && fault.Data.Message != "" {
		return gateText(fault.Data.Message)
	}
	return requestFailed(m)
}

func syncMemoryList(m *Model) tea.Cmd {
	s := memoryListState(m)
	if v := s.view; v != nil && (m.offline() || v.incarnation != m.state.Incarnation) {
		s.view = nil
	}
	return nil
}

func memoryListShown(m *Model, v *memoryList) parts.MemoryListState {
	st := v.state
	st.Now = m.now().In(m.options.Zone)
	return st
}

func memoryListFrame(m *Model) string {
	f := m.frame
	f.Spin = m.spin
	v := memoryListState(m).view
	return f.MemoryListFrame(m.options.Workspace, m.options.RedirectedFromHome, memoryListShown(m, v), exitNotice(m))
}
