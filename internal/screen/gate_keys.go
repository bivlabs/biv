package screen

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

type gateReply struct {
	owner       *gate
	incarnation string
	approval    *p.Approval
	question    *p.Question
	err         error
}

func (m *Model) sendGate(g *gate, decision p.Decision, answer p.Answer) tea.Cmd {
	c := m.gates.peer
	if c == nil {
		m.notice = m.words("Not connected yet.", "아직 연결되지 않았어요.")
		return nil
	}
	g.sending, g.armed = true, false
	id, incarnation, key := g.gateID, m.state.Incarnation, rand.Text()
	var private string
	if g.q != nil && g.q.Private != nil {
		private, answer, g.text = strings.TrimSpace(answer.Text), p.Answer{}, editor{}
	}
	source := typedAnswerSource(answer, g.text.typed)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r := gateReply{owner: g, incarnation: incarnation}
		if id.question {
			out, err := c.AnswerQuestion(ctx, p.QuestionAnswerParams{RequestKey: key, ID: id.id, Revision: id.revision, SHA256: id.digest, Answer: answer, InputSource: source, Private: private})
			r.question, r.err = &out.Question, err
		} else {
			out, err := c.DecideApproval(ctx, p.ApprovalDecideParams{RequestKey: key, ID: id.id, Revision: id.revision, SHA256: id.digest, Decision: decision})
			r.approval, r.err = &out.Approval, err
		}
		return r
	}
}

func (m *Model) gateReply(r gateReply) {
	g := r.owner
	if r.incarnation != m.state.Incarnation {
		return
	}
	g.sending = false
	delete(m.gates.settling, g.item)
	var e *p.Error
	other := errors.As(r.err, &e) && e.Data != nil && e.Data.Kind == p.ErrAlreadyDecided
	if other {
		r.approval, r.question = e.Data.Approval, e.Data.Question
	} else if r.err != nil {
		if m.gates.front() == g {
			m.notice = m.words("Couldn't confirm your reply. Review the card before trying again.", "답변을 확인하지 못했어요. 카드를 확인하고 다시 시도해 주세요.")
		}
		return
	}
	m.finishGate(g, r.approval, r.question, other)
}

func (m *Model) gateKey(k tea.KeyPressMsg) (bool, tea.Cmd) {
	key := k.String()
	g := m.gates.front()
	if g == nil {
		return m.stopKey(key)
	}
	if key == "ctrl+o" {
		if i, ok := m.state.Items[g.item]; ok && m.frame.Size != parts.Tiny {
			return true, m.openDetail(i)
		}
		return true, nil
	}
	if g.sending {
		return true, nil
	}
	if key == "?" && m.frame.Size != parts.Tiny && !g.free() && m.input.text == "" {
		m.help = true
		g.armed = false
		return true, nil
	}
	if key == "esc" {
		if !g.shown || k.IsRepeat {
			return true, nil
		}
		if g.armed {
			g.armed = false
			return true, nil
		}
		if g.q != nil && g.q.Required && g.q.Interview == 0 {
			g.needsAnswer = true
			return true, nil
		}
		return true, m.sendGate(g, p.DecisionDeny, p.Answer{})
	}
	if g.q == nil && m.frame.Size != parts.Tiny && (m.input.text != "" || len(m.images) != 0 || m.reading || m.sending) {
		g.armed = false
		return false, nil
	}
	switch key {
	case "up", "down":
		if g.free() && m.frame.Size != parts.Tiny && g.text.move(key, answerWidth(m.frame)) {
			return true, nil
		}
		last := 1
		if g.q != nil {
			last = len(g.q.Choices)
			if !g.q.AllowText && last > 0 {
				last--
			}
		}
		if key == "up" {
			g.selected = max(0, g.selected-1)
		} else {
			g.selected = min(last, g.selected+1)
		}
		g.armed = false
		return true, nil
	case "enter":
		if !g.shown || k.IsRepeat {
			return true, nil
		}
		if g.q != nil {
			a := g.answer()
			if len(a.Choices) == 0 && strings.TrimSpace(a.Text) == "" {
				return true, nil
			}
			return true, m.sendGate(g, "", a)
		}
		if g.selected != 0 {
			return true, m.sendGate(g, p.DecisionDeny, p.Answer{})
		}
		if g.a.Effect != p.EffectOutbound {
			if m.now().Sub(g.shownAt) < 500*time.Millisecond {
				return true, nil
			}
			if !g.armed {
				g.armed = true
				return true, nil
			}
		}
		return true, m.sendGate(g, p.DecisionApprove, p.Answer{})
	}
	if g.q == nil {
		if k.Text != "" {
			g.armed = false
		}
		return false, nil
	}
	if g.free() {
		switch key {
		case "shift+enter", "alt+enter", "ctrl+j":
			if g.q.Private == nil {
				g.text.insertFrom("\n", true)
			}
		default:
			if !g.text.edit(key) && k.Text != "" {
				g.text.insertFrom(k.Text, true)
			}
		}
		return true, nil
	}
	if g.q.Multiple && (key == "space" || k.Text == " ") {
		if g.checked == nil {
			g.checked = make(map[int]bool)
		}
		g.checked[g.selected] = !g.checked[g.selected]
	}
	return key != "?", nil
}

func typedAnswerSource(a p.Answer, typed bool) p.InputSource {
	switch {
	case a.Text == "":
		return ""
	case !typed:
		return p.InputPasted
	case len(a.Choices) == 0:
		return p.InputTyped
	}
	return ""
}

func (g *gate) answer() p.Answer {
	var a p.Answer
	if g.free() || g.q.Multiple && g.q.AllowText {
		a.Text = g.text.text
	}
	for n, c := range g.q.Choices {
		if g.q.Multiple && g.checked[n] || !g.q.Multiple && n == g.selected {
			a.Choices = append(a.Choices, c.ID)
		}
	}
	return a
}

type stopReply struct {
	turn p.TurnID
	err  error
}

func currentTurnID(m *Model) p.TurnID {
	if t := m.activeTurn(); t != nil {
		return t.ID
	}
	return ""
}

func (m *Model) stopKey(key string) (bool, tea.Cmd) {
	if computer := m.state.Computer; key == "esc" && computer != nil && computer.Active && !computer.Paused {
		c, id := m.gates.peer, currentTurnID(m)
		m.gates.stop = ""
		if c == nil {
			return true, nil
		}
		return true, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, err := c.PauseComputer(ctx, p.ComputerPauseParams{RequestKey: rand.Text(), Paused: true})
			return stopReply{id, err}
		}
	}
	if m.gates.stop != "" {
		id := m.gates.stop
		m.gates.stop = ""
		if key != "enter" {
			return key == "esc", nil
		}
		c := m.gates.peer
		if c == nil || id != currentTurnID(m) {
			return true, nil
		}
		return true, stopTurn(c, id)
	}
	if key == "esc" {
		if t := currentTurnID(m); t != "" {
			m.gates.stop = t
			return true, nil
		}
	}
	return false, nil
}
