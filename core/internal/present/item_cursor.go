package present

import (
	"maps"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	p "github.com/bivlabs/biv/core/protocol"
)

type ItemCursor struct {
	State     p.TurnState  `json:"state,omitempty"`
	Approvals []gateCursor `json:"approvals,omitempty"`
	Questions []gateCursor `json:"questions,omitempty"`
	Ended     bool         `json:"ended,omitempty"`
	Reply     bool         `json:"reply,omitempty"`
	Thought   bool         `json:"thought,omitempty"`
	Loop      bool         `json:"loop,omitempty"`
	Plan      bool         `json:"plan,omitempty"`
	Source    bool         `json:"source,omitempty"`
	Recheck   bool         `json:"recheck,omitempty"`
	Report    bool         `json:"report,omitempty"`
	Previews  []string     `json:"previews,omitempty"`
	Parts     []string     `json:"parts,omitempty"`
}

type gateCursor struct {
	ID       string `json:"id"`
	Revision uint64 `json:"revision"`
	SHA256   string `json:"sha256"`
}

type ItemStarts struct {
	run   *Run
	waits map[string][]p.ItemID
}

func ResumeItems(id p.TurnID, c ItemCursor, lookup func(string) p.ItemKind) *ItemStarts {
	r := NewRun(English, lookup)
	r.turn.ID, r.turn.State = id, c.State
	r.turn.Items = []p.Item{{}}
	for _, g := range c.Approvals {
		r.pending[g.ID] = gateIndex{gate: len(r.approvals)}
		r.approvals = append(r.approvals, p.Approval{ID: g.ID, Revision: g.Revision, SHA256: g.SHA256})
	}
	for _, g := range c.Questions {
		r.asking[g.ID] = gateIndex{gate: len(r.questions)}
		r.questions = append(r.questions, p.Question{ID: g.ID, Revision: g.Revision, SHA256: g.SHA256})
	}
	if c.Loop {
		r.loop = &loopView{hasPlan: c.Plan, sourceOpen: c.Source, rechecking: c.Recheck, checked: c.Report, parts: map[core.RunID]int{}}
		for _, id := range c.Parts {
			r.loop.parts[core.RunID(id)] = 0
		}
	}
	if c.Ended {
		r.turn.EndedAt = new(time.Time)
	}
	r.replyText.open, r.thought.open = c.Reply, c.Thought
	for _, key := range c.Previews {
		r.previews[key] = preview{}
	}
	return &ItemStarts{run: r}
}

func (i *ItemStarts) Apply(e core.Event, start func(p.ItemID, p.ItemKind)) {
	i.ApplyEnds(e, start, func(p.ItemID) {}, func(p.ItemID) {})
}

func (i *ItemStarts) ApplyEnds(e core.Event, start func(p.ItemID, p.ItemKind), resume, end func(p.ItemID)) {
	for _, v := range i.run.Apply(e) {
		switch v.Kind {
		case ItemStarted:
			start(v.Item.ID, v.Item.Kind)
		case ItemCompleted:
			end(v.Item.ID)
		case ApprovalRequested:
			i.hold(v.Approval.ID, v.Approval.Item, e.Approval.ToolCall.ID)
		case QuestionRequested:
			i.hold(v.Question.ID, i.run.turn.Items[i.run.asking[v.Question.ID].item].ID, e.Question.ToolCallID)
		case ApprovalResolved:
			i.release(v.Approval.ID, resume)
		case QuestionAnswered:
			i.release(v.Question.ID, resume)
		}
	}
}

func (i *ItemStarts) hold(gate string, item p.ItemID, call string) {
	held := []p.ItemID{item}
	if c := i.run.tools[call]; c != nil {
		held = append(held, i.run.turn.Items[c.index].ID)
	}
	if i.waits == nil {
		i.waits = make(map[string][]p.ItemID)
	}
	i.waits[gate] = held
}

func (i *ItemStarts) release(gate string, resume func(p.ItemID)) {
	for _, id := range i.waits[gate] {
		resume(id)
	}
	delete(i.waits, gate)
}

func (i *ItemStarts) Cursor() ItemCursor {
	r := i.run
	c := ItemCursor{State: r.turn.State, Ended: r.turn.EndedAt != nil, Reply: r.replyText.open, Thought: r.thought.open, Previews: slices.Sorted(maps.Keys(r.previews)),
		Loop: r.loop != nil, Plan: r.loop != nil && r.loop.hasPlan, Source: r.loop != nil && r.loop.sourceOpen,
		Recheck: r.loop != nil && r.loop.rechecking, Report: r.loop != nil && (r.loop.wrote || r.loop.checked)}
	if r.loop != nil {
		for id := range r.loop.parts {
			c.Parts = append(c.Parts, string(id))
		}
		slices.Sort(c.Parts)
	}
	for _, id := range slices.Sorted(maps.Keys(r.pending)) {
		a := r.approvals[r.pending[id].gate]
		c.Approvals = append(c.Approvals, gateCursor{id, a.Revision, a.SHA256})
	}
	for _, id := range slices.Sorted(maps.Keys(r.asking)) {
		q := r.questions[r.asking[id].gate]
		c.Questions = append(c.Questions, gateCursor{id, q.Revision, q.SHA256})
	}
	return c
}
