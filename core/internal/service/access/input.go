package access

import (
	"context"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/memory"
)

func (s Checks) Input(ctx context.Context, p control.Principal, id string, requireClassified bool, input any) error {
	if err := OwnerInput(p, input); err != nil {
		return err
	}
	if p.IsOperator() {
		return nil
	}
	if !p.Valid() {
		return control.ErrUnauthorized
	}
	workspace := ""
	switch value := input.(type) {
	case *core.Request:
		return s.Execution(ctx, p, *value)
	case *core.Instruction:
		run, _, err := s.Engine.Status(core.RunID(id))
		if err != nil {
			return control.ErrForbidden
		}
		return s.Images(ctx, p, run.Request.Workspace, value.Images)
	case *core.GoalSpec:
		if !GoalGrants(p, value.Grants, value.Template) {
			return control.ErrForbidden
		}
		for _, id := range value.SourceRuns {
			if run, _, err := s.Engine.Status(id); err != nil || !s.Run(p, run) {
				return control.ErrForbidden
			}
		}
		return s.Execution(ctx, p, value.Template)
	case *core.GoalRecoveryRequest:
		if !p.HasGrant("read") {
			return control.ErrForbidden
		}
		return s.RunReference(p, value.UncertainRun)
	case *core.GoalChange:
		if value.RecoveryReviewID != "" && !p.HasGrant("read") {
			return control.ErrForbidden
		}
		if value.Action == "assign" {
			return control.ErrForbidden
		}
		goal, err := s.Engine.GoalForControl(ctx, id)
		if err != nil {
			return control.ErrForbidden
		}
		if value.Grants != nil && !GoalGrants(p, *value.Grants, goal.Spec.Template) {
			return control.ErrForbidden
		}
		return s.RunReference(p, value.ReconciledRun)
	case *core.QueueChange:
		if !Workspace(p, value.Workspace) {
			return control.ErrForbidden
		}
		if value.Action == "abandon" && !OwnerClient(p) {
			return control.ErrForbidden
		}
		if value.Request != nil {
			if !p.HasGrant("submit") {
				return control.ErrForbidden
			}
			if err := s.Execution(ctx, p, *value.Request); err != nil {
				return err
			}
		}
		return s.RunReference(p, value.AfterRunID)
	case *drafts.Change:
		if value.Images != nil {
			if err := s.Images(ctx, p, value.Workspace, *value.Images); err != nil {
				return err
			}
		}
		workspace = value.Workspace
	case *intents.Change:
		document, err := intents.ParseDocument(value.Document)
		if err != nil {
			return err
		}
		return s.Images(ctx, p, value.Workspace, document.Original.Images)
	case *core.RecoveryReleaseRequest:
		if !OwnerClient(p) {
			return control.ErrForbidden
		}
		workspace = value.Workspace
	case *core.SessionLabelChange:
		workspace = value.Workspace
	case *core.ShellRequest:
		workspace = value.Workspace
	case *core.Recall:
		workspace = value.Workspace
	case *core.Quit:
		workspace = value.Workspace
	case *lsp.StartRequest:
		workspace = value.Workspace
	case *core.EditorRequest:
		workspace = value.Workspace
	case *core.LSPEditRequest:
		server, err := s.Engine.LSP.Snapshot(value.ServerID)
		if err != nil {
			return control.ErrForbidden
		}
		workspace = server.Request.Workspace
	case *core.ReviewRequest:
		for _, check := range value.Checks {
			if err := s.RunReference(p, check.RunID); err != nil {
				return err
			}
		}
		return nil
	case *core.TaskMessageRequest:
		return s.RunReference(p, value.To)
	case *core.MemoryDecisionRequest:
		return s.RunReference(p, value.RunID)
	case *memory.ControlChange:
		workspace = value.Workspace
	case *core.MemoryEligibilityRequest:
		if err := value.Validate(); err != nil {
			return err
		}
		if !Workspace(p, value.Workspace) {
			return control.ErrForbidden
		}
		for _, source := range value.Sources {
			if err := s.RunReference(p, source.RunID); err != nil {
				return err
			}
		}
		return nil
	case *core.MemoryApplicabilityChange:
		return s.MemoryApplicability(p, value.ControlKey, true)
	case *memory.Change:
		if !Memory(p, value.Scope, value.Workspace, "write") {
			return control.ErrForbidden
		}
		if value.Metadata != nil {
			for _, source := range value.Metadata.Sources {
				if !Workspace(p, source.Workspace) {
					return control.ErrForbidden
				}
				if err := s.RunReference(p, core.RunID(source.RunID)); err != nil {
					return err
				}
			}
		}
		return nil
	case *core.ProposalStateChange:
		if !Workspace(p, value.Workspace) {
			return control.ErrForbidden
		}
		inbox, err := s.Engine.ProposalInbox(ctx, value.Workspace)
		if err != nil {
			return err
		}
		for _, entry := range inbox.Entries {
			if entry.Key != value.Key {
				continue
			}
			for _, source := range entry.Sources {
				run, _, err := s.Engine.Status(source.RunID)
				if err != nil || !s.Run(p, run) || s.Execution(ctx, p, run.Request) != nil {
					return control.ErrForbidden
				}
			}
		}
		return nil
	default:
		if requireClassified {
			return control.ErrForbidden
		}
		return nil
	}
	if !Workspace(p, workspace) || p.Descriptor().GoalID != "" {
		return control.ErrForbidden
	}
	return nil
}
