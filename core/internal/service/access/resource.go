package access

import (
	"context"
	"sort"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
)

type Resource struct {
	Kind, ID, Workspace, Scope                  string
	Read, GoalIntent, GoalControl, ChangeMemory bool
}

func (s Checks) Resource(ctx context.Context, p control.Principal, resource Resource) error {
	if p.IsOperator() {
		return nil
	}
	allowed := false
	switch resource.Kind {
	case "", "body", "list":
		allowed = true
	case "instance":
		allowed = p.OwnerScope()
	case "workspace":
		allowed = Workspace(p, resource.Workspace) && p.Descriptor().GoalID == ""
		if p.Descriptor().GoalID != "" && resource.GoalIntent {
			goal, err := s.Engine.Goal(ctx, p.Descriptor().GoalID)
			allowed = err == nil && Workspace(p, goal.Spec.Template.Workspace) &&
				resource.Workspace == goal.Spec.Template.Workspace && resource.ID == goal.Intent.Change.ID
		}
	case "run", "run-execution":
		run, _, err := s.Engine.Status(core.RunID(resource.ID))
		allowed = err == nil && s.Run(p, run)
		if allowed && resource.Kind == "run-execution" {
			allowed = s.Execution(ctx, p, run.Request) == nil
		}
	case "goal":
		read := s.Engine.Goal
		if resource.GoalControl {
			read = s.Engine.GoalForControl
		}
		goal, err := read(ctx, resource.ID)
		allowed = err == nil && Workspace(p, goal.Spec.Template.Workspace) && p.AllowsGoal(goal.ID)
		if allowed && !resource.Read {
			allowed = s.Execution(ctx, p, goal.Spec.Template) == nil &&
				GoalGrants(p, goal.Grants, goal.Spec.Template)
		}
	case "process":
		record, _, err := s.Engine.Processes.Status(resource.ID)
		allowed = err == nil && s.Process(p, record)
	case "lsp":
		languageServer, err := s.Engine.LSP.Snapshot(resource.ID)
		allowed = err == nil && Workspace(p, languageServer.Request.Workspace) && p.Descriptor().GoalID == ""
	case "editor":
		editor, err := s.Engine.Editor(resource.ID)
		allowed = err == nil && Workspace(p, editor.Request.Workspace) && p.Descriptor().GoalID == ""
	case "memory":
		if resource.ChangeMemory {
			allowed = true
		} else {
			allowed = Memory(p, resource.Scope, resource.Workspace, "read")
		}
	case "session":
		runs := s.SessionRuns(core.SessionID(resource.ID))
		allowed = len(runs) != 0
		for _, run := range runs {
			allowed = allowed && s.Run(p, run)
		}
	case "image":
		workspace := resource.Workspace
		allowed = Workspace(p, workspace) && p.Descriptor().GoalID == ""
		if allowed && resource.Read {
			owns, err := s.Engine.Images.Owns(ctx, workspace, resource.ID)
			allowed = err == nil && owns
		}
	}
	if !allowed {
		return control.ErrForbidden
	}
	return nil
}

func (s Checks) SessionRuns(id core.SessionID) []core.Run {
	var runs []core.Run
	for _, run := range s.Engine.List() {
		if run.SessionID == id && run.ParentRunID == "" && run.Depth == 0 {
			runs = append(runs, run)
		}
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].SessionIndex < runs[j].SessionIndex })
	return runs
}
