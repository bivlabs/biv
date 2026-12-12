package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/service/access"
)

func workspaceAllowed(p control.Principal, workspace string) bool {
	return access.Workspace(p, workspace)
}

func memoryAllowed(p control.Principal, scope, workspace, action string) bool {
	return access.Memory(p, scope, workspace, action)
}

func (s *Server) runAllowed(p control.Principal, run core.Run) bool {
	return s.checks().Run(p, run)
}

func (s *Server) processAllowed(p control.Principal, process processes.Record) bool {
	return s.checks().Process(p, process)
}

func (s *Server) authorizeResource(r *http.Request, rule routePermission) error {
	return s.checks().Resource(r.Context(), authority(r).principal, access.Resource{
		Kind: rule.target, ID: r.PathValue("id"),
		Workspace: r.URL.Query().Get("workspace"), Scope: r.URL.Query().Get("scope"),
		Read: r.Method == http.MethodGet, ChangeMemory: r.Method == http.MethodPost,
		GoalIntent:  r.Pattern == "GET /v1/intents/{id}",
		GoalControl: r.Pattern == "POST /v1/goals/{id}/controls",
	})
}
