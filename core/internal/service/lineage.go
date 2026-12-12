package service

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

type catalog struct {
	empty  map[p.ThreadID]reservation
	groups map[p.ThreadID][]core.Run
	runs   map[core.RunID]core.Run
}

func (s *Threads) catalog() catalog {
	s.mu.Lock()
	c := catalog{maps.Clone(s.empty), make(map[p.ThreadID][]core.Run), make(map[core.RunID]core.Run)}
	s.mu.Unlock()
	for _, r := range s.Engine.List() {
		if r.Depth == 0 && r.ParentRunID == "" && !core.MemoryExtractionRun(r) {
			id := p.ThreadID(r.SessionID)
			c.groups[id] = append(c.groups[id], r)
			c.runs[r.ID] = r
		}
	}
	for _, group := range c.groups {
		slices.SortFunc(group, func(a, b core.Run) int { return cmp.Compare(a.SessionIndex, b.SessionIndex) })
	}
	return c
}

func (s *Threads) history(ctx context.Context, who control.Principal, id p.ThreadID) ([]core.Run, error) {
	return s.lineage(ctx, who, s.catalog(), id)
}

func (s *Threads) lineage(ctx context.Context, who control.Principal, cat catalog, id p.ThreadID) ([]core.Run, error) {
	r, empty := cat.empty[id]
	own := cat.groups[id]
	if len(own) == 0 && !empty {
		return nil, core.ErrNotFound
	}
	if empty && !access.Workspace(who, r.workspace) {
		return nil, control.ErrForbidden
	}
	ref := r.fork
	if len(own) > 0 {
		ref = own[0].Request.Fork
	}
	all := own
	seen := map[core.SessionID]bool{core.SessionID(id): true}
	for ref != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		src, ok := cat.runs[ref.RunID]
		if !ok {
			return nil, core.ErrNotFound
		}
		if src.Depth != 0 || src.ParentRunID != "" || src.Sequence < ref.Sequence || seen[src.SessionID] || len(seen) > maxForkLinks {
			return nil, fmt.Errorf("%w: invalid fork history", core.ErrConflict)
		}
		seen[src.SessionID] = true
		prefix := cat.groups[p.ThreadID(src.SessionID)]
		if src.SessionIndex < 1 || src.SessionIndex > len(prefix) || prefix[src.SessionIndex-1].ID != src.ID {
			return nil, core.ErrConflict
		}
		prefix = slices.Clone(prefix[:src.SessionIndex])
		prefix[len(prefix)-1].Sequence = ref.Sequence
		ref = prefix[0].Request.Fork
		all = append(prefix, all...)
	}
	for _, run := range all {
		if !s.Checks.Run(who, run) {
			return nil, control.ErrForbidden
		}
	}
	return all, nil
}
