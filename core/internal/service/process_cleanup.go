package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

type ProcessCleanup struct {
	access.Checks
	owners map[core.RunID]bool
}

func (s ProcessCleanup) Cleanup(ctx context.Context, who control.Principal, q p.ProcessCleanupParams) (p.ProcessListResult, error) {
	out := p.ProcessListResult{Processes: []p.Process{}}
	if err := require(who, "control"); err != nil {
		return out, err
	}
	if q.RequestKey == "" || !filepath.IsAbs(q.Workspace) {
		return out, core.ErrInvalid
	}
	workspace := filepath.Clean(q.Workspace)
	manager := s.Engine.Processes
	var stopping []string
	for _, r := range manager.List() {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if r.Owner.Workspace != workspace || r.State != processes.Running {
			continue
		}
		if s.owners != nil && !s.owners[core.RunID(r.Owner.RunID)] {
			continue
		}
		run, _, err := s.Engine.Status(core.RunID(r.Owner.RunID))
		if errors.Is(err, core.ErrNotFound) {
			continue
		}
		if err != nil {
			return out, err
		}
		if run.State == core.Running || !s.Run(who, run) {
			continue
		}
		if err := who.Commit(ctx, func() error { return manager.Cancel(r.ID) }); err != nil {
			return out, err
		}
		stopping = append(stopping, r.ID)
	}
	for _, id := range stopping {
		r, err := awaitProcessEnd(ctx, manager, id)
		if err != nil {
			return out, err
		}
		if r.State != processes.Cancelled {
			continue
		}
		cmd := strings.Join(r.Request.Argv, " ")
		out.Processes = append(out.Processes, p.Process{ID: p.ProcessID(r.ID), Thread: p.ThreadID(r.Owner.SessionID),
			Workspace: r.Owner.Workspace, Command: cmd, State: p.WorkStopped, ExitCode: r.ExitCode,
			StartedAt: r.CreatedAt, Display: p.Display{Title: fmt.Sprintf("%.80s", cmd)}})
	}
	return out, ctx.Err()
}

func awaitProcessEnd(ctx context.Context, manager *processes.Manager, id string) (processes.Record, error) {
	for {
		r, changed, err := manager.Status(id)
		if err != nil || r.State != processes.Running {
			return r, err
		}
		select {
		case <-ctx.Done():
			return processes.Record{}, ctx.Err()
		case <-changed:
		}
	}
}

func (s *Threads) finishTreeStop(ctx context.Context, who control.Principal, root core.Run, key string, intent core.Event) (uint64, error) {
	tree, err := s.Engine.Tasks(root.ID)
	if err != nil {
		return 0, err
	}
	owners := make(map[core.RunID]bool, len(tree.Tasks))
	for _, task := range tree.Tasks {
		owners[task.ID] = true
		for {
			r, changed, err := s.Engine.Status(task.ID)
			if err != nil {
				return 0, err
			}
			if r.State != core.Running {
				break
			}
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-changed:
			}
		}
	}
	clean := ProcessCleanup{Checks: s.Checks, owners: owners}
	if _, err := clean.Cleanup(ctx, who, p.ProcessCleanupParams{Workspace: root.Request.Workspace, RequestKey: key}); err != nil {
		return 0, err
	}
	var targets core.TreeStopTargets
	if err := json.Unmarshal([]byte(intent.Text), &targets); err != nil {
		return 0, err
	}
	for _, id := range targets.Processes {
		if _, err := awaitProcessEnd(ctx, s.Engine.Processes, id); err != nil {
			return 0, err
		}
	}
	r, _, err := s.Engine.Status(root.ID)
	return r.Sequence, err
}
