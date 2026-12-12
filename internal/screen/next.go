package screen

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/bivlabs/biv/internal/screen/view"
)

const maxNext = 32

const (
	nextFailed      = string(p.TurnFailed)
	nextStopped     = string(p.TurnStopped)
	nextNeedsAnswer = "needs_answer"
	nextAway        = "away"
	nextUnconfirmed = "unconfirmed"
	nextHeld        = "held"
	nextUnsent      = "unsent"
)

type nextItem struct {
	text   string
	source p.InputSource
	key    string
}

type nextList struct {
	path    string
	items   []nextItem
	waiting string
	turn    p.TurnID
}

type nextSlot struct {
	lists map[p.ThreadID]*nextList

	restored       int
	restoredText   string
	restoredThread p.ThreadID
}

type nextReply struct {
	thread    p.ThreadID
	item      nextItem
	result    submitResult
	skillsOff bool
	note      string
}

func init() {
	register(feature{
		name: "next", rank: 30,
		synced:  syncNext,
		message: nextMessage,
		claim: func(m *Model, _ tea.KeyPressMsg) (bool, tea.Cmd) {
			if s := saved(m); s.restored > 0 && m.input.text != s.restoredText {
				s.restored = 0
			}
			return false, nil
		},
	})
}

func saved(m *Model) *nextSlot { return slot[nextSlot](m) }

func openList(m *Model) *nextList {
	id := m.options.Thread
	if id == "" {
		return nil
	}
	s := saved(m)
	if l := s.lists[id]; l != nil {
		return l
	}
	if s.lists == nil {
		s.lists = make(map[p.ThreadID]*nextList)
	}
	l := &nextList{}
	if m.draftPath != "" {
		l.path = m.draftPath + ".next"
	}
	s.lists[id] = l
	return l
}

func (l *nextList) texts() []string {
	texts := make([]string, len(l.items))
	for i, item := range l.items {
		texts[i] = item.text
	}
	return texts
}

func (l *nextList) store(m *Model) {
	data := ""
	if len(l.items) > 0 {
		encoded, _ := json.Marshal(l.texts())
		data = string(encoded)
	}
	if l.path == "" || storeDraft(l.path, data) != nil {
		m.draftWarning()
	}
}

func restoreNext(m *Model) {
	s := saved(m)
	id := m.options.Thread
	if l := s.lists[id]; l != nil {
		if _, running := m.live.ActiveTurns[l.turn]; l.turn != "" && !running {
			l.turn, l.waiting = "", nextAway
		}
		return
	}
	path := m.draftPath + ".next"
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var texts []string
	if err != nil || json.Unmarshal(data, &texts) != nil {
		m.notice = m.words("Couldn't read the saved draft.", "저장한 입력 내용을 읽지 못했어요.")
		return
	}
	text := m.input.text
	for _, t := range texts {
		if text != "" {
			text += "\n\n"
		}
		text += t
	}
	if storeDraft(m.draftPath, text) != nil {
		m.draftWarning()
		return
	}
	m.input = editor{}
	m.input.insert(text)
	if storeDraft(path, "") != nil {
		m.draftWarning()
	}
	if len(texts) > 0 {
		s.restored, s.restoredText, s.restoredThread = len(texts), text, id
	}
}

func nextTab(m *Model) bool {
	l := openList(m)
	if l == nil {
		return false
	}
	if m.activeTurn() != nil && savable(m) {
		if len(l.items) >= maxNext {
			m.notice = m.words("You can save up to 32 requests for next.", "다음 요청은 32개까지 저장할 수 있어요.")
			return true
		}
		source := p.InputPasted
		if m.input.typed {
			source = p.InputTyped
		}
		l.items = append(l.items, nextItem{text: m.input.text, source: source})
		l.store(m)
		m.input = editor{}
		m.changed()
		return true
	}
	if m.input.text == "" && len(l.items) > 0 {
		last := l.items[len(l.items)-1]
		m.input = editor{}
		m.insert(last.text)
		l.items = l.items[:len(l.items)-1]
		l.store(m)
		return true
	}
	return false
}

func savable(m *Model) bool {
	return strings.TrimSpace(m.input.text) != "" && len(m.images) == 0 && !slashInput(m)
}

func asking(s view.State, t *p.Turn) bool {
	if t.State == p.TurnWaiting {
		return true
	}
	for _, a := range s.Approvals {
		if a.Turn == t.ID && a.Decision == nil {
			return true
		}
	}
	for _, q := range s.Questions {
		if q.Turn == t.ID && q.Answer == nil && !q.Expired {
			return true
		}
	}
	return false
}

func syncNext(m *Model) tea.Cmd {
	l := openList(m)
	if l == nil {
		return nil
	}
	if t := m.activeTurn(); t != nil {
		if t.ID != l.turn {
			l.turn, l.waiting = t.ID, ""
		}
		if asking(m.state, t) {
			l.waiting = nextNeedsAnswer
		} else if l.waiting == nextNeedsAnswer {
			l.waiting = ""
		}
		return nil
	}
	if l.turn == "" {
		return nil
	}
	ended, last := l.turn, m.state.LastTerminal
	l.turn = ""
	if l.waiting == nextNeedsAnswer {
		l.waiting = ""
	}
	switch {
	case last.ID != ended:
		if l.waiting == "" {
			l.waiting = nextUnconfirmed
		}
	case last.State == p.TurnFailed || last.State == p.TurnStopped:
		l.waiting = string(last.State)
	case last.State == p.TurnCompleted && l.waiting == "":
		return startNext(m, l)
	}
	return nil
}

func startNext(m *Model, l *nextList) tea.Cmd {
	if len(l.items) == 0 {
		return nil
	}
	if m.offline() || m.peer == nil || m.sending || m.waitingSince != nil {
		l.waiting = nextHeld
		return nil
	}
	item := l.items[0]
	if item.key == "" {
		item.key = rand.Text()
	}
	l.items = slices.Delete(l.items, 0, 1)
	l.store(m)
	q := p.TurnStartParams{RequestKey: item.key, Thread: m.options.Thread, Text: item.text, InputSource: item.source}
	var note string
	q.Options, note, q.Text = toolLimitOptions(m, item.text)
	if note != "" {
		m.notice = note
	}
	only := skillsOnlyFor(m, q.Text)
	peer, incarnation := m.peer, m.state.Incarnation
	m.sending, m.waitingSince = true, new(m.now())
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		var said string
		if only != nil {
			q.Options, said = only(ctx, q.Options)
		}
		r := sendStart(ctx, peer, q, incarnation)
		var fault *p.Error
		if r.err != nil && ctx.Err() == nil && !errors.As(r.err, &fault) {
			r = sendStart(ctx, peer, q, incarnation)
		}
		reply := nextReply{thread: q.Thread, item: item, result: r, skillsOff: note != "" || said != ""}
		if said != "" {
			reply.note = toolLimitJoin(note, said)
		}
		return reply
	}
}

func nextMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	r, ok := msg.(nextReply)
	if !ok {
		return false, nil
	}
	open := r.thread == m.options.Thread
	if open {
		m.sending = false
	}
	if r.result.err != nil {
		if open {
			m.waitingSince = nil
		}
		if l := saved(m).lists[r.thread]; l != nil {
			l.items = slices.Insert(l.items, 0, r.item)
			l.waiting = nextUnsent
			l.store(m)
		}
		return true, nil
	}
	if open && r.note != "" {
		m.notice = r.note
	}
	if open && m.frame.Full {
		if !r.skillsOff {
			m.notice = m.frame.Copy.Next.Started
		}
	} else if open {
		m.printQueue = append(m.printQueue, parts.NextStartedLine(m.frame))
	}
	return true, featureSubmitted(m, r.result)
}

func nextRows(m *Model, f parts.Frame) []string {
	var rows []string
	s := saved(m)
	if s.restored > 0 && s.restoredThread == m.options.Thread && m.input.text == s.restoredText {
		rows = append(rows, parts.NextDraftRestoredLine(f, s.restored))
	}
	if l := s.lists[m.options.Thread]; l != nil {
		rows = append(rows, parts.NextRows(f, parts.NextState{Items: l.texts(), Waiting: l.waiting})...)
	}
	return rows
}

func nextHint(m *Model, f parts.Frame, working bool) string {
	if m.offline() || m.gates.front() != nil || openCard(m) != nil {
		return ""
	}
	count := 0
	if l := saved(m).lists[m.options.Thread]; l != nil {
		count = len(l.items)
	}
	return parts.NextHint(f, working && savable(m), m.input.text != "", count > 0)
}
