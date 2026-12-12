package screen

import (
	"cmp"
	"context"
	"crypto/rand"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

const goBackHeight = 14

type goBackRequest struct {
	text     string
	pictures []p.BlobRef
	at       time.Time
	source   p.ThreadID
	after    p.TurnID
}

type goBackPoint struct {
	thread p.ThreadID
	after  p.TurnID
}

type goBackCard struct {
	thread   p.ThreadID
	requests []goBackRequest
	state    parts.GoBackState
	busy     bool
}

type goBackSlot struct {
	hint  string
	exits exitExpired
	card  *goBackCard
	keys  map[goBackPoint]string
}

type goBackReply struct {
	conversationReply
	point    goBackPoint
	text     string
	pictures []p.BlobRef
	retry    bool
}

func init() {
	register(feature{
		name: "go-back", rank: 30,
		synced:   goBackSynced,
		message:  goBackMessage,
		claim:    goBackClaim,
		cardOpen: func(m *Model) bool { return goBackState(m).card != nil },
		cardKey:  goBackKey,
		card:     goBackRows,
		footer:   goBackFooter,
	})
}

func goBackState(m *Model) *goBackSlot { return slot[goBackSlot](m) }

func goBackIdle(m *Model) bool {
	return m.input.text == "" && len(m.images) == 0 && m.activeTurn() == nil && m.waitingSince == nil &&
		!m.sending && !m.reading && m.request == nil && m.threads != nil && m.options.Thread != "" &&
		m.gates.front() == nil && len(m.gates.settling) == 0 && m.gates.stop == "" && m.exit.wait == nil &&
		m.detail == nil && !m.help && m.list == nil && openView(m) == nil && openCard(m) == nil && !m.offline()
}

func goBackClaim(m *Model, k tea.KeyPressMsg) (bool, tea.Cmd) {
	s := goBackState(m)
	armed := s.hint != "" && m.notice == s.hint && s.exits == m.exit.generation
	if armed && k.String() == "esc" && k.IsRepeat {
		return true, nil
	}
	if armed {
		m.notice = ""
	}
	s.hint = ""
	if k.String() != "esc" || k.IsRepeat || !goBackIdle(m) {
		return false, nil
	}
	requests := goBackRequests(m)
	if len(requests) == 0 {
		return false, nil
	}
	if !armed {
		s.hint = m.words("Press Esc again to go back to an earlier request.", "Esc를 한 번 더 누르면 이전 요청으로 돌아갈 수 있어요.")
		s.exits, m.notice = m.exit.generation, s.hint
		return true, nil
	}
	s.card = &goBackCard{thread: m.options.Thread, requests: requests, state: parts.GoBackState{Rows: goBackList(requests)}}
	return true, nil
}

func goBackRequests(m *Model) []goBackRequest {
	owner, at := map[p.TurnID]p.ThreadID{}, map[p.TurnID]time.Time{}
	for _, t := range m.history.Turns {
		owner[t.ID], at[t.ID] = t.Thread, t.StartedAt
	}
	for id, t := range m.state.ActiveTurns {
		if _, ok := at[id]; !ok {
			at[id] = t.StartedAt
		}
	}
	var requests []goBackRequest
	var last p.TurnID
	before, asked := map[p.TurnID]p.TurnID{}, map[p.TurnID]bool{}
	for _, id := range m.state.Order {
		i := m.state.Items[id]
		if i.Turn == "" {
			continue
		}
		if _, seen := before[i.Turn]; !seen {
			before[i.Turn], last = last, i.Turn
		}
		if i.Kind != p.ItemMessage || i.Role != p.RoleUser || asked[i.Turn] {
			continue
		}
		asked[i.Turn] = true
		r := goBackRequest{text: i.Text, at: at[i.Turn], after: before[i.Turn]}
		if i.Detail != nil {
			r.pictures = i.Detail.Blobs
		}
		if r.after != "" {
			r.source = cmp.Or(owner[r.after], m.state.TurnThreads[r.after], m.options.Thread)
		}
		requests = append(requests, r)
	}
	return requests
}

func goBackList(requests []goBackRequest) []parts.GoBackRow {
	latest := requests[len(requests)-1]
	rows := []parts.GoBackRow{{Text: latest.text, At: latest.at, Retry: true, Images: len(latest.pictures)}}
	for _, r := range slices.Backward(requests) {
		rows = append(rows, parts.GoBackRow{Text: r.text, At: r.at, Images: len(r.pictures)})
	}
	return rows
}

func goBackKey(m *Model, k tea.KeyPressMsg) tea.Cmd {
	s := goBackState(m)
	c, key := s.card, k.String()
	if c.busy || k.IsRepeat && (key == "enter" || key == "esc") {
		return nil
	}
	switch key {
	case "esc":
		s.card = nil
	case "up":
		c.state.Selected = max(0, c.state.Selected-1)
	case "down":
		c.state.Selected = min(len(c.state.Rows)-1, c.state.Selected+1)
	case "enter":
		return goBackPick(m, c)
	}
	return nil
}

func goBackPick(m *Model, c *goBackCard) tea.Cmd {
	s := goBackState(m)
	n, retry := len(c.requests), c.state.Selected == 0
	r := c.requests[n-1]
	if !retry {
		r = c.requests[n-c.state.Selected]
	}
	point := goBackPoint{thread: c.thread}
	if r.after != "" {
		point = goBackPoint{thread: r.source, after: r.after}
	}
	if s.keys == nil {
		s.keys = map[goBackPoint]string{}
	}
	if s.keys[point] == "" {
		s.keys[point] = rand.Text()
	}
	key, peer, workspace := s.keys[point], m.threads, m.options.Workspace
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	req := &conversationRequest{action: "go-back", cancel: cancel}
	m.request, c.busy = req, true
	return func() tea.Msg {
		defer cancel()
		reply := goBackReply{conversationReply: conversationReply{owner: req}, point: point, text: r.text, pictures: r.pictures, retry: retry}
		if point.after == "" {
			var res p.ThreadResult
			res, reply.err = peer.StartThread(ctx, p.ThreadStartParams{RequestKey: key, Workspace: workspace})
			reply.history.Thread = res.Thread
			return reply
		}
		res, err := peer.ForkThread(ctx, p.ThreadForkParams{RequestKey: key, Thread: point.thread, AfterTurn: point.after})
		if err == nil {
			reply.history, err = readConversation(ctx, peer, res.Thread.ID)
		}
		reply.err = err
		return reply
	}
}

func goBackMessage(m *Model, msg tea.Msg) (bool, tea.Cmd) {
	r, ok := msg.(goBackReply)
	if !ok {
		return false, nil
	}
	s := goBackState(m)
	s.card = nil
	if r.owner != m.request {
		return true, nil
	}
	acceptConversation(m, r.conversationReply)
	if r.err != nil || r.history.Thread.ID == "" || m.options.Thread != r.history.Thread.ID {
		return true, nil
	}
	delete(s.keys, r.point)
	m.input = editor{}
	m.insert(r.text)
	var cmd tea.Cmd
	if r.retry {
		for _, ref := range r.pictures {
			m.images = append(m.images, attachment{ref: ref})
		}
		if cmd = m.submit(m.input.text); cmd != nil && m.waitingSince != nil {
			cmd = tea.Batch(cmd, m.motionTick())
		}
	}
	return true, tea.Batch(cmd, goBackNotice(m, r.retry), memoryLearnSwitched(m))
}

func goBackNotice(m *Model, retry bool) tea.Cmd {
	if m.frame.Full || m.frame.Size == parts.Tiny {
		c := m.frame.Copy.GoBack
		m.notice = c.DoneEdit
		if retry {
			m.notice = c.DoneRetry
		}
		return nil
	}
	cmd := m.commitFinished()
	m.printQueue = append(m.printQueue, m.frame.GoBackNotice(retry)...)
	return tea.Batch(cmd, m.flush())
}

func goBackSynced(m *Model) tea.Cmd {
	s := goBackState(m)
	if c := s.card; c != nil && !c.busy && (m.offline() || m.activeTurn() != nil || c.thread != m.options.Thread) {
		s.card = nil
	}
	return nil
}

func goBackRows(m *Model, height int) []string {
	c := goBackState(m).card
	h := min(height, goBackHeight)
	c.state.Now = m.now()
	c.state.Top, _ = m.frame.GoBackVisible(c.state, h)
	rows, _ := m.frame.GoBackCard(c.state, h)
	return rows
}

func goBackFooter(m *Model, f parts.Frame, now time.Time) (string, bool) {
	return f.GoBackFooter(goBackState(m).card.state, now), true
}
