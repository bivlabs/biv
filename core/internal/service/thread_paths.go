package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

type ThreadPaths struct{ Threads *Threads }

func (s ThreadPaths) List(ctx context.Context, who control.Principal, q p.ThreadPathsParams) (p.ThreadPathsResult, error) {
	out := p.ThreadPathsResult{Paths: []p.ThreadPath{}}
	cut, err := s.Threads.Cut(ctx, who, q.Thread)
	if err != nil {
		return out, err
	}
	if err := readableCut(s.Threads, who, q.Thread, cut); err != nil {
		return out, err
	}
	limit := q.Limit
	if limit == 0 {
		limit = core.DefaultWorkspacePaths
	}
	if limit < 1 || limit > core.MaxWorkspacePaths {
		return out, fmt.Errorf("%w: limit must be 1..%d", core.ErrInvalid, core.MaxWorkspacePaths)
	}
	top := q.Query == ""
	query := core.WorkspacePathQuery{Query: q.Query, Limit: limit}
	if top {
		query.Folder, query.Limit = true, core.MaxWorkspacePaths
	}
	paths, err := s.Threads.Engine.WorkspacePaths(ctx, cut.Workspace, query)
	if err != nil {
		return out, err
	}
	for _, path := range paths {
		if len(out.Paths) == limit {
			break
		}
		if top && strings.HasPrefix(path.Path, ".") {
			continue
		}
		out.Paths = append(out.Paths, p.ThreadPath{Path: path.Path, Dir: path.Dir})
	}
	return out, nil
}

func readableCut(s *Threads, who control.Principal, id p.ThreadID, cut ThreadCut) error {
	if cut.thread != id || !access.Workspace(who, cut.Workspace) {
		return control.ErrForbidden
	}
	for _, r := range cut.Runs {
		if !s.Checks.Run(who, r) {
			return control.ErrForbidden
		}
	}
	return nil
}
