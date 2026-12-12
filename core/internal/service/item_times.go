package service

import (
	"context"
	"io"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	p "github.com/bivlabs/biv/core/protocol"
)

func (s *Threads) ItemTimes(ctx context.Context, who control.Principal, q p.ItemTimesParams) (p.ItemTimesResult, error) {
	out := p.ItemTimesResult{Times: []p.ItemTime{}}
	if err := require(who, "read"); err != nil {
		return out, err
	}
	if q.Thread == "" || q.Items == nil || len(q.Items) > p.MaxItemTimes {
		return out, core.ErrInvalid
	}
	runs, err := s.history(ctx, who, q.Thread)
	if err != nil {
		return out, err
	}
	want := make(map[p.ItemID]bool, len(q.Items))
	for _, id := range q.Items {
		want[id] = true
	}
	found := make(map[p.ItemID]time.Time)
	took := make(map[p.ItemID]int64)
	lookup := core.ToolItemKindLookup(s.Engine)
	for _, run := range runs {
		from := make(map[p.ItemID]time.Time)
		starts := present.ResumeItems(p.TurnID(run.ID), present.ItemCursor{}, lookup)
		for pos := uint64(0); pos < run.Sequence && (len(want) > 0 || len(from) > 0); {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			events, err := exportBatch(s.Engine, run, pos)
			if err != nil {
				return out, err
			}
			if len(events) == 0 {
				return out, io.ErrUnexpectedEOF
			}
			for _, event := range events {
				at := event.Time
				starts.ApplyEnds(event, func(id p.ItemID, _ p.ItemKind) {
					if want[id] {
						found[id], from[id] = at, at
						delete(want, id)
					}
				}, func(id p.ItemID) {
					if _, open := from[id]; open {
						from[id] = at
					}
				}, func(id p.ItemID) {
					if since, open := from[id]; open {
						if d := at.Sub(since).Milliseconds(); d > 0 {
							took[id] = d
						}
						delete(from, id)
					}
				})
				pos = event.Sequence
			}
		}
	}
	for _, id := range q.Items {
		if at := found[id]; !at.IsZero() {
			out.Times = append(out.Times, p.ItemTime{Item: id, At: at, DurationMS: took[id]})
			delete(found, id)
		}
	}
	return out, nil
}
