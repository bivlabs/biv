package service

import (
	"bytes"
	"context"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

type ThreadCut struct {
	thread      p.ThreadID
	reservation reservation
	empty       bool
	Workspace   string
	Runs        []core.Run
}

func (s *Threads) Cut(ctx context.Context, who control.Principal, id p.ThreadID) (ThreadCut, error) {
	if err := require(who, "read"); err != nil {
		return ThreadCut{}, err
	}
	cat := s.catalog()
	r, empty := cat.empty[id]
	runs, err := s.lineage(ctx, who, cat, id)
	if err != nil {
		return ThreadCut{}, err
	}
	ws := ""
	if len(runs) > 0 {
		ws = runs[0].Request.Workspace
	} else if empty {
		ws = r.workspace
	} else {
		return ThreadCut{}, core.ErrConflict
	}
	return ThreadCut{thread: id, Workspace: ws, Runs: runs, reservation: r, empty: empty}, nil
}

func (s *Threads) Export(ctx context.Context, who control.Principal, cut ThreadCut) ([]string, error) {
	if err := exportAccess(s, who, cut); err != nil {
		return nil, err
	}
	parts := make([]string, 0, len(cut.Runs))
	for _, run := range cut.Runs {
		var b bytes.Buffer
		stream, err := PrepareExport(s.Engine, []core.Run{run}, run.SessionID, "jsonl", &b)
		if err != nil {
			return nil, err
		}
		if err = stream(ctx, exportFlush(ctx, s)); err != nil {
			return nil, err
		}
		parts = append(parts, b.String())
	}
	return parts, ctx.Err()
}

func exportAccess(s *Threads, who control.Principal, cut ThreadCut) error {
	if err := require(who, "read"); err != nil {
		return err
	}
	if !access.Workspace(who, cut.Workspace) {
		return control.ErrForbidden
	}
	for _, run := range cut.Runs {
		if err := s.RunReference(who, run.ID); err != nil {
			return err
		}
	}
	return nil
}

func exportFlush(ctx context.Context, s *Threads) func() error {
	if s.ExportCheckpoint == nil {
		return ctx.Err
	}
	return func() error { return s.ExportCheckpoint(ctx) }
}
