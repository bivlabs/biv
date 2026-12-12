package server

import (
	"context"
	"net/http"
	"strings"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/service/access"
)

type authorizationKey struct{}

type authorizedMux struct {
	*http.ServeMux
	server *Server
}

func (m *authorizedMux) HandleFunc(pattern string, handler http.HandlerFunc) {
	m.ServeMux.HandleFunc(pattern, m.server.authorized(pattern, handler))
}

type requestAuthority struct {
	server    *Server
	principal control.Principal
}

func authority(r *http.Request) requestAuthority {
	value, _ := r.Context().Value(authorizationKey{}).(requestAuthority)
	return value
}

func (s *Server) authorized(pattern string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pattern == "GET /v1/health" || pattern == "GET /v1/capabilities" {
			next(w, r)
			return
		}
		if s.Control == nil {
			writeError(w, control.ErrClosed)
			return
		}
		headers := r.Header.Values("Authorization")
		if len(headers) != 1 || !strings.HasPrefix(headers[0], "Bearer ") {
			writeError(w, control.ErrUnauthorized)
			return
		}
		principal, err := s.Control.Authenticate(strings.TrimPrefix(headers[0], "Bearer "))
		if err != nil {
			writeError(w, err)
			return
		}
		rule := permission(pattern)
		if !access.Grant(principal, rule.grant) {
			writeError(w, control.ErrForbidden)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		go func() {
			select {
			case <-principal.Done():
				cancel()
			case <-ctx.Done():
			}
		}()
		r = r.WithContext(context.WithValue(ctx, authorizationKey{}, requestAuthority{s, principal}))
		if err := s.authorizeResource(r, rule); err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(&authorizedResponse{ResponseWriter: w, principal: principal}, r)
	}
}

type authorizedResponse struct {
	http.ResponseWriter
	principal control.Principal
}

func (w *authorizedResponse) Write(data []byte) (int, error) {
	if !w.principal.Valid() {
		return 0, control.ErrRevoked
	}
	return w.ResponseWriter.Write(data)
}

func (w *authorizedResponse) WriteHeader(status int) {
	if w.principal.Valid() {
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *authorizedResponse) FlushError() error {
	if !w.principal.Valid() {
		return control.ErrRevoked
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *authorizedResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type routePermission struct {
	grant  string
	target string
}

func permission(pattern string) routePermission {
	switch pattern {
	case "POST /v1/shutdown", "POST /v1/client-sessions", "DELETE /v1/client-sessions/{id}",
		"POST /v1/client-sessions/setup":
		return routePermission{"operator", ""}
	case "POST /v1/auth", "POST /v1/auth/{provider}/refresh", "DELETE /v1/auth/{provider}/{mode}",
		"POST /v1/auth/logins", "GET /v1/auth/logins/{id}", "DELETE /v1/auth/logins/{id}",
		"GET /v1/auth/logins/{id}/events", "GET /v1/auth/changes/{id}", "GET /v1/auth/claude-code", "POST /v1/auth/claude-code", "GET /v1/recovery", "POST /v1/skills/reload",
		"GET /v1/skills/packs", "POST /v1/skills/packs", "POST /v1/skills/folders",
		"PUT /v1/models/roster", "GET /v1/diagnostics/bodies/{id}":
		return routePermission{control.ManageGrant, ""}
	case "GET /v1/auth":
		return routePermission{"auth.read", ""}
	case "GET /v1/models", "GET /v1/models/catalog", "GET /v1/models/roster", "GET /v1/models/default", "GET /v1/models/slots",
		"GET /v1/quota", "GET /v1/quota/query":
		return routePermission{"read", ""}
	case "PUT /v1/models/default", "DELETE /v1/models/default", "PUT /v1/models/slots":
		return routePermission{"control", "instance"}
	case "GET /v1/diagnostics/failures/summary":
		return routePermission{"read", "instance"}
	case "GET /v1/runs", "GET /v1/goals", "GET /v1/processes", "GET /v1/lsp", "GET /v1/inputs":
		return routePermission{"read", "list"}
	case "GET /v1/workspaces/inspect", "GET /v1/workspaces/paths", "GET /v1/workspaces/holds", "GET /v1/work/pending", "GET /v1/usage", "GET /v1/resources", "GET /v1/scheduler",
		"GET /v1/intents", "GET /v1/intents/{id}", "GET /v1/sessions/labels",
		"GET /v1/queues", "GET /v1/queues/events", "GET /v1/skills",
		"GET /v1/skills/{scope}/{id}", "GET /v1/skills/check", "GET /v1/skills/folders", "GET /v1/drafts", "GET /v1/editors", "GET /v1/diagnostics":
		return routePermission{"read", "workspace"}
	case "POST /v1/runs", "POST /v1/goals":
		return routePermission{"submit", "body"}
	case "POST /v1/intents", "POST /v1/sessions/labels", "POST /v1/queues", "PUT /v1/drafts",
		"POST /v1/sessions/interrupt", "POST /v1/sessions/dequeue", "POST /v1/workspaces/quit", "POST /v1/recovery/releases":
		return routePermission{"control", "body"}
	case "POST /v1/lsp", "POST /v1/editors", "POST /v1/shell":
		return routePermission{"exec", "body"}
	case "POST /v1/images":
		return routePermission{"control", "image"}
	case "GET /v1/images/{id}":
		return routePermission{"read", "image"}
	case "GET /v1/memory", "POST /v1/memory", "POST /v1/memory/proposals", "GET /v1/memory/{id}",
		"GET /v1/memory/{id}/history", "GET /v1/memory/{id}/sources/{index}":
		return routePermission{"memory", "memory"}
	case "GET /v1/memory/applicability", "POST /v1/memory/applicability":
		return routePermission{"memory", "body"}
	case "GET /v1/memory/controls", "POST /v1/memory/sources/eligibility":
		return routePermission{"read", "body"}
	case "POST /v1/memory/controls":
		return routePermission{"control", "body"}
	case "POST /v1/memory/gate", "GET /v1/memory/conversations", "POST /v1/memory/forget", "POST /v1/memory/erasures":
		return routePermission{"memory", "memory"}
	case "GET /v1/runs/{id}", "GET /v1/runs/{id}/events", "GET /v1/runs/{id}/approvals",
		"GET /v1/runs/{id}/questions", "GET /v1/runs/{id}/proposals", "GET /v1/runs/{id}/graphs",
		"GET /v1/runs/{id}/graphs/{graph}", "GET /v1/runs/{id}/tasks", "GET /v1/runs/{id}/tasks/{task}":
		return routePermission{"read", "run"}
	case "POST /v1/runs/{id}/cancel", "POST /v1/runs/{id}/tasks/{task}/cancel",
		"POST /v1/runs/{id}/graphs/{graph}/cancel":
		return routePermission{"control", "run"}
	case "POST /v1/runs/{id}/instructions", "POST /v1/runs/{id}/approvals",
		"POST /v1/runs/{id}/answers", "POST /v1/runs/{id}/reviews",
		"POST /v1/runs/{id}/acceptances", "POST /v1/runs/{id}/proposals",
		"POST /v1/runs/{id}/lsp-reviews", "POST /v1/runs/{id}/task-messages":
		return routePermission{"control", "run-execution"}
	case "POST /v1/runs/{id}/lsp-decisions":
		return routePermission{"write", "run-execution"}
	case "POST /v1/runs/{id}/processes":
		return routePermission{"exec", "run-execution"}
	case "POST /v1/runs/{id}/tasks", "POST /v1/runs/{id}/teams", "POST /v1/runs/{id}/graphs":
		return routePermission{"submit", "run-execution"}
	case "GET /v1/goals/{id}", "GET /v1/goals/{id}/events", "GET /v1/goals/{id}/activity":
		return routePermission{"read", "goal"}
	case "POST /v1/goals/{id}/controls", "POST /v1/goals/{id}/recovery-review":
		return routePermission{"control", "goal"}
	case "GET /v1/processes/{id}", "GET /v1/processes/{id}/events",
		"GET /v1/processes/{id}/secret-prompt", "GET /v1/processes/{id}/secret-receipts/{request}":
		return routePermission{"read", "process"}
	case "POST /v1/processes/{id}/cancel":
		return routePermission{"control", "process"}
	case "POST /v1/processes/{id}/stdin", "POST /v1/processes/{id}/secret-input",
		"POST /v1/processes/{id}/resize":
		return routePermission{"exec", "process"}
	case "GET /v1/lsp/{id}", "POST /v1/lsp/{id}/query":
		return routePermission{"read", "lsp"}
	case "DELETE /v1/lsp/{id}":
		return routePermission{"control", "lsp"}
	case "GET /v1/editors/{id}":
		return routePermission{"read", "editor"}
	case "POST /v1/editors/{id}/finish", "DELETE /v1/editors/{id}":
		return routePermission{"control", "editor"}
	case "GET /v1/sessions/{id}/export":
		return routePermission{"read", "session"}
	case "POST /v1/sessions/import":
		return routePermission{"submit", "workspace"}
	case "GET /v1/proposals":
		return routePermission{"read", "workspace"}
	case "POST /v1/proposals/state":
		return routePermission{"control", "body"}
	default:
		return routePermission{}
	}
}
