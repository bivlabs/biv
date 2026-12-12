package service

import (
	"context"
	"errors"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

type ThreadSearch struct{ Threads *Threads }

func (t ThreadSearch) Search(ctx context.Context, who control.Principal, q p.ThreadSearchParams) (p.ThreadSearchResult, error) {
	out := p.ThreadSearchResult{Matches: []p.ThreadMatch{}}
	if err := require(who, "read"); err != nil {
		return out, err
	}
	if q.Workspace != "" && !access.Workspace(who, q.Workspace) {
		return out, control.ErrForbidden
	}
	if q.Limit < 0 || q.Limit > p.ThreadSearchLimit {
		return out, core.ErrInvalid
	}
	if q.Limit == 0 {
		q.Limit = p.ThreadSearchLimit
	}
	s := t.Threads
	cat := s.catalog()
	shown := map[p.ThreadID]bool{}
	for id, group := range cat.groups {
		if q.Workspace != "" && group[0].Request.Workspace != q.Workspace {
			continue
		}
		_, err := s.lineage(ctx, who, cat, id)
		if err == nil {
			shown[id] = true
		} else if !errors.Is(err, control.ErrForbidden) {
			return out, err
		}
	}
	found, err := core.SearchRuns(ctx, s.Engine, q.Query, p.ThreadSearchLimit, func(run core.Run) bool {
		_, top := cat.runs[run.ID]
		return top && shown[p.ThreadID(run.SessionID)]
	}, s.Recall)
	if err != nil {
		return out, err
	}
	out.Complete = found.Complete
	for _, m := range core.ConversationsBySession(found.Matches, q.Limit) {
		out.Matches = append(out.Matches, p.ThreadMatch{Thread: p.ThreadID(m.SessionID), Turn: p.TurnID(m.RunID),
			Role: string(m.Role), Time: m.Time, Excerpt: m.Excerpt})
	}
	return out, nil
}
