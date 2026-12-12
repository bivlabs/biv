package access

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
)

type Checks struct{ Engine *core.Engine }

func Workspace(p control.Principal, workspace string) bool {
	if p.IsOperator() {
		return true
	}
	if !p.AllowsWorkspace(workspace) || !filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace {
		return false
	}
	resolved, err := filepath.EvalSymlinks(workspace)
	return errors.Is(err, os.ErrNotExist) || err == nil && resolved == workspace
}

func Memory(p control.Principal, scope, workspace, action string) bool {
	switch scope {
	case "user":
		return p.HasGrant("memory.user." + action)
	case "workspace":
		return Workspace(p, workspace) && p.HasGrant("memory.workspace."+action)
	case "all":
		return Memory(p, "workspace", workspace, action) && Memory(p, "user", "", action)
	default:
		return false
	}
}

func RunMemory(p control.Principal, run core.Run) bool {
	return run.Request.MemoryScope == "" || Memory(p, run.Request.MemoryScope, run.Request.Workspace, "read")
}

func (s Checks) Run(p control.Principal, run core.Run) bool {
	if !Workspace(p, run.Request.Workspace) {
		return false
	}
	if p.Descriptor().GoalID == "" {
		return RunMemory(p, run) && p.Valid()
	}
	if goal, err := s.Engine.Goal(context.Background(), p.Descriptor().GoalID); err == nil &&
		p.AllowsGoal(goal.ID) && slices.Contains(goal.Spec.SourceRuns, run.ID) {
		return true
	}
	for {
		if run.Request.Goal != nil {
			return p.AllowsGoal(run.Request.Goal.ID)
		}
		if run.ParentRunID == "" {
			return false
		}
		parent, _, err := s.Engine.Status(run.ParentRunID)
		if err != nil || parent.Depth >= run.Depth {
			return false
		}
		run = parent
	}
}

func (s Checks) Process(p control.Principal, process processes.Record) bool {
	if !Workspace(p, process.Owner.Workspace) {
		return false
	}
	if p.Descriptor().GoalID == "" {
		return p.Valid()
	}
	run, _, err := s.Engine.Status(core.RunID(process.Owner.RunID))
	return err == nil && s.Run(p, run)
}

func Grant(p control.Principal, grant string) bool {
	return grant != "" && (grant == "memory" || p.HasGrant(grant))
}
