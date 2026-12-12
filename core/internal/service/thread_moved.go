package service

import (
	"cmp"
	"context"
	"slices"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

type ThreadMoved struct{ Threads *Threads }

func (t ThreadMoved) List(ctx context.Context, who control.Principal, q p.ThreadMovedParams) (p.ThreadMovedResult, error) {
	out := p.ThreadMovedResult{Threads: []p.Thread{}}
	if err := require(who, "read"); err != nil {
		return out, err
	}
	if err := reservationWorkspace(who, q.Workspace); err != nil {
		return out, err
	}
	for _, folder := range core.MovedFolders(t.Threads.Engine, ctx, q.Workspace) {
		if !access.Workspace(who, folder) {
			continue
		}
		for cursor := ""; ; {
			page, err := t.Threads.List(ctx, who, p.ThreadListParams{Workspace: folder, Cursor: cursor, Limit: 100})
			if err != nil {
				return out, err
			}
			for _, thread := range page.Threads {
				if thread.Turns > 0 {
					out.Threads = append(out.Threads, thread)
				}
			}
			if cursor = page.Next; cursor == "" {
				break
			}
		}
	}
	slices.SortFunc(out.Threads, func(a, b p.Thread) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(a.ID, b.ID))
	})
	out.Threads = out.Threads[:min(len(out.Threads), p.ThreadMovedLimit)]
	return out, nil
}

func movedFork(ctx context.Context, e *core.Engine, who control.Principal, named, source string) (workspace, from string, err error) {
	if named == "" || named == source {
		return source, "", nil
	}
	if err := reservationWorkspace(who, named); err != nil {
		return "", "", err
	}
	if !slices.Contains(core.MovedFolders(e, ctx, named), source) {
		return "", "", core.ErrInvalid
	}
	return named, source, nil
}
