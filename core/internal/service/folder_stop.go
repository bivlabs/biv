package service

import (
	"context"
	"slices"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

type FolderStop struct{ access.Checks }

func (s FolderStop) Stop(ctx context.Context, who control.Principal, q p.FolderStopParams) (p.FolderStopResult, error) {
	if err := require(who, "control"); err != nil {
		return p.FolderStopResult{}, err
	}
	id := access.Caller(who)
	if id == "" || who.Descriptor().GoalID != "" || !access.Workspace(who, q.Workspace) {
		return p.FolderStopResult{}, control.ErrForbidden
	}
	work := context.WithoutCancel(ctx)
	return core.StopFolder(work, s.Engine, core.Quit{RequestID: q.RequestKey, ClientID: id, Workspace: q.Workspace},
		func(write func() error) error { return who.Commit(ctx, write) },
		func(run core.Run) bool { return access.RunMemory(who, run) },
		func(owners map[core.RunID]bool, live []string, receipt *p.FolderStopResult) error {
			clean := ProcessCleanup{Checks: s.Checks, owners: owners}
			stopped, err := clean.Cleanup(work, who, p.ProcessCleanupParams{Workspace: q.Workspace, RequestKey: q.RequestKey})
			if err != nil {
				return err
			}
			for _, proc := range stopped.Processes {
				live = append(live, string(proc.ID))
			}
			slices.Sort(live)
			for _, id := range slices.Compact(live) {
				proc, _, err := s.Engine.Processes.Status(id)
				if err != nil {
					return err
				}
				if proc.State == processes.Running {
					return core.ErrConflict
				}
				if proc.State == processes.Cancelled {
					receipt.Processes = append(receipt.Processes, p.ProcessID(id))
				} else {
					receipt.EndedProcesses = append(receipt.EndedProcesses, p.ProcessID(id))
				}
			}
			return nil
		})
}
