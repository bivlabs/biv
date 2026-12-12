package screen

import (
	"strings"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/parts"
)

var handoutStates = map[p.ItemState]string{p.ItemRunning: "running", p.ItemCompleted: "done",
	p.ItemFailed: "failed", p.ItemResultUnknown: "stopped"}

func handoutJoin(r *stepRuns, current *p.ItemID, id p.ItemID, canJoin func(head, id p.ItemID) bool) {
	if *current == "" || !canJoin(*current, id) {
		*current = id
	}
	r.handouts[*current] = append(r.handouts[*current], id)
	r.handoutHead[id] = *current
}

func handoutSettle(r *stepRuns, m *Model) {
	for head, members := range r.handouts {
		done := true
		for _, id := range members {
			switch m.state.Items[id].State {
			case p.ItemCompleted:
			case p.ItemRunning:
				r.handoutRunning[head], r.open[head] = true, true
				done = false
			default:
				done = false
			}
		}
		if done {
			for _, id := range members[1:] {
				r.folded[id] = true
			}
		}
		if r.handoutRunning[head] || m.printed[head] {
			continue
		}
		for _, id := range members {
			if s := m.state.Items[id].State; s == p.ItemFailed || s == p.ItemResultUnknown {
				r.handoutInPlace[id] = true
			}
		}
	}
}

func (r stepRuns) handoutLive(id p.ItemID) bool {
	return r.handoutRunning[r.handoutHead[id]] || r.handoutInPlace[id]
}

func handoutLine(m *Model, r stepRuns, id p.ItemID) string {
	members := r.handouts[id]
	if len(members) == 0 {
		return ""
	}
	f := m.frame
	f.Spin = m.spin
	s := parts.PartRowsState{Selected: -1, Now: m.now()}
	for k, member := range members {
		i := m.state.Items[member]
		row := parts.PartRow{Line: i.Display.Title, State: handoutStates[i.State]}
		if d := i.Detail; d != nil && d.Part != nil {
			row.Started = d.Part.Started
		}
		if member == m.focus && r.handoutLive(member) {
			s.Selected = k
		}
		s.Rows = append(s.Rows, row)
	}
	return strings.Join(parts.PartRows(f, s), "\n")
}

func handoutOrder(r stepRuns, ids []p.ItemID) []p.ItemID {
	out := make([]p.ItemID, 0, len(ids))
	for _, id := range ids {
		head := r.handoutHead[id]
		if head != "" && head != id {
			continue
		}
		out = append(out, id)
		for _, member := range r.handouts[id][min(1, len(r.handouts[id])):] {
			if !r.folded[member] {
				out = append(out, member)
			}
		}
	}
	return out
}

func handoutTail(m *Model, i p.Item) []p.Item {
	r := runs(m)
	members := r.handouts[i.ID]
	if len(members) < 2 || r.handoutRunning[i.ID] {
		return nil
	}
	tail := make([]p.Item, 0, len(members)-1)
	for _, id := range members[1:] {
		tail = append(tail, m.state.Items[id])
	}
	return tail
}
