package access

import (
	"context"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/images"
	"github.com/bivlabs/biv/core/internal/provider"
)

func GoalGrants(p control.Principal, grants core.GoalGrants, template core.Request) bool {
	return (!grants.Write || p.HasGrant("write")) && (!grants.Exec || p.HasGrant("exec")) &&
		(!grants.MemoryWrite || Memory(p, template.MemoryScope, template.Workspace, "write"))
}

func (s Checks) RunReference(p control.Principal, id core.RunID) error {
	if id == "" {
		return nil
	}
	run, _, err := s.Engine.Status(id)
	if err != nil || !s.Run(p, run) || !RunMemory(p, run) {
		return control.ErrForbidden
	}
	return nil
}

func (s Checks) WorkAccess(p control.Principal) core.WorkAccess {
	return core.WorkAccess{Run: func(id core.RunID) bool { return Grant(p, "read") && s.RunReference(p, id) == nil }, Commit: p.Commit}
}

func (s Checks) Images(ctx context.Context, p control.Principal, workspace string, refs []images.Ref) error {
	if !Workspace(p, workspace) {
		return control.ErrForbidden
	}
	for _, ref := range refs {
		owns, err := s.Engine.Images.Owns(ctx, workspace, ref.ID)
		if err != nil {
			return err
		}
		if !owns {
			return control.ErrForbidden
		}
	}
	return nil
}

func (s Checks) Execution(ctx context.Context, p control.Principal, request core.Request) error {
	if p.IsOperator() {
		return nil
	}
	if !Workspace(p, request.Workspace) || p.Descriptor().GoalID != "" ||
		request.Auth == provider.APIKey && !p.HasGrant("billing.api-key") ||
		request.AllowWrite && !p.HasGrant("write") || (request.AllowExec || request.CodeMap) && !p.HasGrant("exec") ||
		request.MemoryScope != "" && !Memory(p, request.MemoryScope, request.Workspace, "read") ||
		request.AllowMemoryWrite && !Memory(p, request.MemoryScope, request.Workspace, "write") {
		return control.ErrForbidden
	}
	if err := s.Images(ctx, p, request.Workspace, request.Images); err != nil {
		return err
	}
	references := []core.RunID{request.SourceRunID}
	if request.MemoryExtraction != nil {
		if err := request.MemoryExtraction.Validate(); err != nil {
			return err
		}
		for _, source := range request.MemoryExtraction.Sources {
			references = append(references, source.RunID)
		}
	}
	if request.Fork != nil {
		references = append(references, request.Fork.RunID)
	}
	if request.ReviewReference != nil {
		references = append(references, request.ReviewReference.RunID)
	}
	for _, id := range references {
		if err := s.RunReference(p, id); err != nil {
			return err
		}
	}
	for _, id := range request.LSPServers {
		server, err := s.Engine.LSP.Snapshot(id)
		if err != nil || server.Request.Workspace != request.Workspace {
			return control.ErrForbidden
		}
	}
	return nil
}
