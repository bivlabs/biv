package access

import (
	"context"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
)

func applicabilityError(code, message string) error {
	return &core.MemoryApplicabilityError{Code: "memory_applicability_" + code, Message: message}
}

func (s Checks) MemoryApplicability(p control.Principal, key memory.ControlKey, write bool) error {
	if !OwnerClient(p) || !p.HasGrant("read") || !Memory(p, "user", "", "read") ||
		write && (!p.HasGrant("control") || !Memory(p, "user", "", "write")) {
		return applicabilityError("forbidden", "This client cannot manage shared memory.")
	}
	if key.Validate() != nil {
		return applicabilityError("invalid", "Choose an existing conversation to manage shared memory.")
	}
	if err := s.MemoryControlSession(p, key); err != nil {
		return applicabilityError("forbidden", "This management conversation is not accessible.")
	}
	return nil
}

func (s Checks) ApplicabilityAccess(ctx context.Context, p control.Principal) core.MemoryApplicabilityAccess {
	return core.MemoryApplicabilityAccess{
		Owner: OwnerClient(p), Principal: p.Descriptor().ID,
		CanChange: p.HasGrant("control") && Memory(p, "user", "", "write"),
		Run:       func(id core.RunID) bool { return s.RunReference(p, id) == nil },
		Key:       func(key memory.Key) bool { return Memory(p, key.Scope, key.Workspace, "read") },
		Source: func(source memory.Source) bool {
			if !Workspace(p, source.Workspace) {
				return false
			}
			if source.GoalID != "" && !p.AllowsGoal(source.GoalID) {
				return false
			}
			if source.RunID != "" {
				if goal, err := s.Engine.Goal(ctx, source.RunID); err == nil {
					return p.AllowsGoal(goal.ID)
				}
			}
			return s.RunReference(p, core.RunID(source.RunID)) == nil
		},
		Commit: p.Commit,
	}
}

func (s Checks) MemoryControlSession(p control.Principal, key memory.ControlKey) error {
	if err := key.Validate(); err != nil {
		return err
	}
	if !Workspace(p, key.Workspace) {
		return control.ErrForbidden
	}
	for _, run := range s.SessionRuns(core.SessionID(key.SessionID)) {
		if run.Request.Workspace != key.Workspace || !s.Run(p, run) {
			return control.ErrForbidden
		}
	}
	return nil
}
