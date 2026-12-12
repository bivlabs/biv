package rpc

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	p "github.com/bivlabs/biv/core/protocol"
)

type snapshotIndex struct {
	threads   map[p.ThreadID]*p.Thread
	first     map[p.ThreadID]string
	latest    map[p.ThreadID]latestTurn
	roots     map[core.RunID]p.ThreadID
	counted   map[core.RunID]bool
	running   map[p.TurnID]*activeTurn
	approvals map[string]p.Approval
	questions map[string]p.Question
	auth      []p.AuthState
	quota     []p.QuotaWindow
	computer  *p.Computer
	removed   map[p.ThreadID]p.ThreadRemoved
}
type latestTurn struct {
	id    p.TurnID
	index int
}
type activeTurn struct {
	turn  p.Turn
	items map[p.ItemID]*activeItem
	order []p.ItemID
}
type activeItem struct {
	item         p.Item
	text, output strings.Builder
}

func newIndex() snapshotIndex {
	return snapshotIndex{
		threads: map[p.ThreadID]*p.Thread{}, first: map[p.ThreadID]string{}, roots: map[core.RunID]p.ThreadID{}, counted: map[core.RunID]bool{},
		latest: map[p.ThreadID]latestTurn{}, removed: map[p.ThreadID]p.ThreadRemoved{},
		running: map[p.TurnID]*activeTurn{}, approvals: map[string]p.Approval{}, questions: map[string]p.Question{},
	}
}
func (x *snapshotIndex) header(r core.Run) *p.Thread {
	if r.ParentRunID != "" {
		return nil
	}
	id := p.ThreadID(r.SessionID)
	t := x.threads[id]
	if t == nil {
		t = &p.Thread{ID: id, Workspace: r.Request.Workspace, CreatedAt: r.CreatedAt}
		x.threads[id] = t
	}
	before := *t
	if !x.counted[r.ID] {
		x.counted[r.ID] = true
		t.Turns++
		if r.SessionIndex == 1 {
			x.roots[r.ID] = id
		}
	}
	if r.CreatedAt.Before(t.CreatedAt) {
		t.CreatedAt = r.CreatedAt
	}
	if r.UpdatedAt.After(t.UpdatedAt) {
		t.UpdatedAt = r.UpdatedAt
	}
	headerChanged := *t != before
	if prev, ok := x.latest[id]; !ok || r.SessionIndex > prev.index || prev.id == p.TurnID(r.ID) {
		if prev.id != p.TurnID(r.ID) || r.State != core.Running {
			t.LastState = present.HeaderState(r.State)
		}
		x.latest[id] = latestTurn{p.TurnID(r.ID), r.SessionIndex}
	}
	if !headerChanged {
		return nil
	}
	return t
}

func (x *snapshotIndex) firstRequest(e core.Event) *p.Thread {
	title := core.FirstRequestTitle(e)
	if title == "" {
		return nil
	}
	id := p.ThreadID(e.Run.SessionID)
	x.first[id] = title
	t := x.threads[id]
	if t == nil || t.Title != "" {
		return nil
	}
	t.Title = title
	return t
}
func (x *snapshotIndex) label(id p.ThreadID, title string, at time.Time) *p.Thread {
	title = cmp.Or(title, x.first[id])
	t := x.threads[id]
	if t == nil || (t.Title == title && !at.After(t.UpdatedAt)) {
		return nil
	}
	t.Title = title
	if at.After(t.UpdatedAt) {
		t.UpdatedAt = at
	}
	return t
}
func (x *snapshotIndex) invalidate(id core.RunID) {
	if thread, ok := x.roots[id]; ok {
		x.threads[thread].Title = ""
		delete(x.first, thread)
	}
	delete(x.running, p.TurnID(id))
	for k, a := range x.approvals {
		if a.Turn == p.TurnID(id) {
			delete(x.approvals, k)
		}
	}
	for k, q := range x.questions {
		if q.Turn == p.TurnID(id) {
			delete(x.questions, k)
		}
	}
}
func (x *snapshotIndex) apply(c present.Change) {
	if t := c.Turn; t != nil && x.latest[t.Thread].id == t.ID {
		x.threads[t.Thread].LastState = t.State
	}
	switch c.Kind {
	case present.TurnStarted:
		x.running[c.Turn.ID] = &activeTurn{turn: *c.Turn, items: map[p.ItemID]*activeItem{}}
	case present.TurnUpdated:
		if t := x.running[c.Turn.ID]; t != nil {
			t.turn = *c.Turn
		}
	case present.TurnCompleted:
		delete(x.running, c.Turn.ID)
	case present.ItemStarted, present.ItemUpdated, present.ItemCompleted:
		t := x.running[c.Item.Turn]
		if t == nil {
			return
		}
		if t.items[c.Item.ID] == nil {
			t.order = append(t.order, c.Item.ID)
		}
		i := &activeItem{item: *c.Item}
		t.items[c.Item.ID] = i
	case present.ItemDelta:
		d := c.Delta
		t := x.running[d.Turn]
		if t == nil {
			return
		}
		i := t.items[d.Item]
		if i == nil {
			return
		}
		if d.Text != "" {
			if i.text.Len() == 0 {
				i.text.WriteString(i.item.Text)
			}
			i.text.WriteString(d.Text)
			i.item.Text = i.text.String()
		}
		if d.Output != "" {
			detail := new(*i.item.Detail)
			if i.output.Len() == 0 {
				i.output.WriteString(detail.Output)
			}
			i.output.WriteString(d.Output)
			detail.Output = i.output.String()
			i.item.Detail = detail
		}
	case present.ApprovalRequested:
		x.approvals[c.Approval.ID] = *c.Approval
	case present.ApprovalResolved:
		delete(x.approvals, c.Approval.ID)
	case present.QuestionRequested:
		x.questions[c.Question.ID] = *c.Question
	case present.QuestionAnswered:
		delete(x.questions, c.Question.ID)
	}
}
func (v *View) snapshotLocked() *p.Snapshot {
	x := &v.index
	s := &p.Snapshot{Threads: []p.Thread{}, Running: []p.Turn{}, Approvals: []p.Approval{}, Questions: []p.Question{},
		Auth: slices.Clone(x.auth), Quota: x.quota, Computer: x.computer}
	for _, id := range slices.Sorted(maps.Keys(x.threads)) {
		s.Threads = append(s.Threads, *x.threads[id])
	}
	for _, id := range slices.Sorted(maps.Keys(x.removed)) {
		s.Removed = append(s.Removed, x.removed[id])
	}
	for _, id := range slices.Sorted(maps.Keys(x.running)) {
		active := x.running[id]
		t := active.turn
		if !v.models {
			t.Provider = ""
		}
		for _, id := range active.order {
			t.Items = append(t.Items, v.fitItem(active.items[id].item))
		}
		s.Running = append(s.Running, t)
	}
	for _, id := range slices.Sorted(maps.Keys(x.approvals)) {
		s.Approvals = append(s.Approvals, x.approvals[id])
	}
	if len(s.Running) == 1 {
		s.Provider = s.Running[0].Provider
	}
	for _, id := range slices.Sorted(maps.Keys(x.questions)) {
		s.Questions = append(s.Questions, x.questions[id])
	}
	return s
}
