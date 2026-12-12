package screen

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

type gatePeer interface {
	DecideApproval(context.Context, p.ApprovalDecideParams) (p.ApprovalResult, error)
	AnswerQuestion(context.Context, p.QuestionAnswerParams) (p.QuestionResult, error)
	StopTurn(context.Context, p.TurnStopParams) (p.TurnResult, error)
	PauseComputer(context.Context, p.ComputerPauseParams) (p.ComputerResult, error)
}

type gateID struct {
	id, digest string
	revision   uint64
	question   bool
}

type gate struct {
	gateID
	a                *p.Approval
	q                *p.Question
	item             p.ItemID
	shown            bool
	shownAt          time.Time
	armed, sending   bool
	needsAnswer      bool
	selected         int
	checked          map[int]bool
	text             editor
	cursorX, cursorY int
}

type gateSlot struct {
	peer       gatePeer
	queue      []*gate
	finished   map[gateID]bool
	lines      map[p.ItemID]string
	unbound    []gateID
	notes      map[gateID]string
	settling   map[p.ItemID]*gate
	resolution uint64
	stop       p.TurnID
}

func (s *gateSlot) front() *gate {
	if len(s.queue) == 0 {
		return nil
	}
	return s.queue[0]
}

func (s *gateSlot) disarm() {
	if g := s.front(); g != nil {
		g.armed = false
	}
}

func (g *gate) free() bool {
	return g.q != nil && g.selected == len(g.q.Choices) && (g.q.AllowText || len(g.q.Choices) == 0)
}

func (g *gate) display() p.Display {
	if g.q != nil {
		return g.q.Display
	}
	return g.a.Display
}

func (m *Model) syncGates() {
	s := &m.gates
	if s.stop != currentTurnID(m) {
		s.stop = ""
	}
	if r := m.state.Resolution; r != nil && r.Seq > s.resolution {
		s.resolution = r.Seq
		for _, g := range s.queue {
			if a := r.Approval; a != nil && !g.question && a.ID == g.id && a.Revision == g.revision && a.SHA256 == g.digest {
				m.finishGate(g, a, nil, !g.sending)
				break
			}
			if q := r.Question; q != nil && g.question && q.ID == g.id && q.Revision == g.revision && q.SHA256 == g.digest {
				m.finishGate(g, nil, q, !g.sending)
				break
			}
		}
	}
	here := func(t p.TurnID) bool {
		if t == "" {
			return m.options.Thread == ""
		}
		turn, ok := m.state.ActiveTurns[t]
		return ok && m.options.Thread != "" && turn.Thread == m.options.Thread
	}
	pending := map[gateID]*gate{}
	for id, a := range m.state.Approvals {
		k := gateID{id, a.SHA256, a.Revision, false}
		if here(a.Turn) && a.Decision == nil && !s.finished[k] {
			pending[k] = &gate{gateID: k, a: &a, item: a.Item}
		}
	}
	for id, q := range m.state.Questions {
		k := gateID{id, q.SHA256, q.Revision, true}
		if here(q.Turn) && q.Answer == nil && !q.Expired && !s.finished[k] {
			pending[k] = &gate{gateID: k, q: &q}
		}
	}
	s.queue = slices.DeleteFunc(s.queue, func(g *gate) bool {
		_, keep := pending[g.gateID]
		delete(pending, g.gateID)
		return !keep
	})
	var added []*gate
	for _, g := range pending {
		added = append(added, g)
	}
	slices.SortFunc(added, func(a, b *gate) int {
		if a.revision == b.revision && a.question != b.question {
			if a.question {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(a.revision, b.revision), cmp.Compare(a.id, b.id))
	})
	for _, g := range added {
		if g.q != nil {
			for _, id := range m.state.Order {
				i := m.state.Items[id]
				if i.Kind == p.ItemQuestion && i.State == p.ItemRunning && i.Turn == g.q.Turn && i.Display == g.q.Display &&
					s.lines[id] == "" && !slices.ContainsFunc(s.queue, func(other *gate) bool { return other.item == id }) {
					g.item = id
					break
				}
			}
		}
		s.queue = append(s.queue, g)
	}
	if s.front() != nil {
		s.stop = ""
	}
}

func (m *Model) finishGate(g *gate, a *p.Approval, q *p.Question, other bool) {
	s := &m.gates
	if s.finished == nil {
		s.finished = make(map[gateID]bool)
		s.lines = make(map[p.ItemID]string)
		s.settling = make(map[p.ItemID]*gate)
		s.notes = make(map[gateID]string)
	}
	if g.sending && g.item != "" {
		s.settling[g.item] = g
	}
	s.finished[g.gateID] = true
	s.queue = slices.DeleteFunc(s.queue, func(entry *gate) bool { return entry == g })
	title := parts.BoundDisplay(g.display(), 48).Title
	var line string
	switch {
	case a != nil && a.Decision != nil:
		switch *a.Decision {
		case p.DecisionApprove:
			line = m.words("✓ Allowed", "✓ 허용함")
			if other {
				line = m.words("· Already allowed in another window.", "· 다른 창에서 이미 허용됐어요.")
			}
		case p.DecisionDeny:
			line = m.words("× Cancelled", "× 취소함")
			if other {
				line = m.words("· Already cancelled in another window.", "· 다른 창에서 취소됐어요.")
			}
		case p.DecisionExpired:
			line = m.words("· Timed out", "· 시간이 지나 닫힘")
		}
		line += " · " + title
	case q != nil:
		var answers []string
		if q.Answer != nil {
			for _, c := range g.q.Choices {
				if slices.Contains(q.Answer.Choices, c.ID) {
					answers = append(answers, c.Label)
				}
			}
			if q.Answer.Text != "" {
				answers = append(answers, q.Answer.Text)
			}
			if q.Answer.Given {
				answers = append(answers, m.words("Key given", "키를 받았어요"))
			}
		}
		line = m.words("· Skipped · ", "· 답하지 않고 넘어감 · ") + title
		if g.q.Private != nil {
			line = m.words("· Key not given · ", "· 키를 넣지 않았어요 · ") + title
		}
		if len(answers) != 0 {
			line = "✓ " + title + " → " + strings.Join(answers, ", ")
		}
		if other && !q.Expired {
			line = m.words("· Answered in another window · ", "· 다른 창에서 답변함 · ") + strings.TrimPrefix(line, "✓ ")
		}
	default:
		line = m.words("· Already decided in another window.", "· 다른 창에서 이미 결정됐어요.")
	}
	line = strings.Join(strings.Fields(inputText(ansi.Strip(line))), " ")
	if g.item != "" {
		s.lines[g.item] = line
	} else {
		if _, ok := s.notes[g.gateID]; !ok {
			s.unbound = append(s.unbound, g.gateID)
		}
		s.notes[g.gateID] = line
	}
}

func (m *Model) itemLine(i p.Item) string {
	if i.Kind == p.ItemQuestion && i.Detail != nil && i.Detail.Answer != nil {
		return m.render(i, m.frame.Layout, m.frame.Theme)
	}
	if line := m.gates.lines[i.ID]; line != "" {
		return "  " + m.frame.Theme.Dim.Render(ansi.Truncate(line, m.frame.Prose-2, "…"))
	}
	for _, g := range m.gates.queue {
		if g.item == i.ID {
			if g == m.gates.front() && g.q != nil {
				return ""
			}
			if g.q != nil && i.Detail != nil && i.Detail.Computer != nil && i.Display.Next != "" {
				instruction := handoffInstruction(m, i)
				if instruction != "" {
					return "  " + m.frame.Theme.Dim.Render(ansi.Truncate(instruction, m.frame.Prose-2, "…"))
				}
			}
			mark := m.words("? Waiting for your answer · ", "? 답변 기다리는 중 · ")
			style := m.frame.Theme.Accent
			if g.a != nil {
				mark = m.words("! Waiting for approval · ", "! 승인 기다리는 중 · ")
				style = m.frame.Theme.Warn
			}
			return "  " + style.Render(ansi.Truncate(mark+parts.BoundDisplay(g.display(), 48).Title, m.frame.Prose-2, "…"))
		}
	}
	return m.render(i, m.frame.Layout, m.frame.Theme)
}

func handoffInstruction(m *Model, i p.Item) string {
	if i.Detail != nil && i.Detail.Computer != nil && i.Display.Next != "" {
		switch i.Detail.Computer.Event {
		case "handoff_waiting":
			return m.words("Finish signing in or the check in Biv's browser, then choose Continue here.", "Biv 브라우저에서 로그인이나 확인을 마친 뒤 여기서 계속하기를 선택해 주세요.")
		case "handoff_quit":
			return gateText(i.Display.Next)
		}
	}
	return ""
}
