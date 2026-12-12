package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
)

func (s *Server) getMemoryControl(w http.ResponseWriter, r *http.Request) {
	key := memory.ControlKey{Workspace: r.URL.Query().Get("workspace"), SessionID: r.URL.Query().Get("session_id")}
	if err := s.authorizeMemoryControlSession(r, key); err != nil {
		writeError(w, err)
		return
	}
	state, err := s.Engine.MemoryControl(r.Context(), key)
	if err != nil {
		writeError(w, err)
		return
	}
	scope := state.MemoryScope
	if scope == "" {
		scope = "workspace"
	}
	if !memoryAllowed(authority(r).principal, scope, key.Workspace, "read") {
		writeError(w, control.ErrForbidden)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) changeMemoryControl(w http.ResponseWriter, r *http.Request) {
	var change memory.ControlChange
	if err := decodeBody(w, r, &change); err != nil {
		writeError(w, err)
		return
	}
	p := authority(r).principal
	if !p.IsOperator() && !ownerClient(p) {
		writeError(w, control.ErrForbidden)
		return
	}
	if err := s.authorizeMemoryControlSession(r, change.ControlKey); err != nil {
		writeError(w, err)
		return
	}
	receipt, err := s.Engine.ChangeMemoryControl(r.Context(), change, core.MemoryControlAccess{
		User:      memoryAllowed(p, "user", "", "write"),
		Workspace: memoryAllowed(p, "workspace", change.Workspace, "write"),
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

func (s *Server) authorizeMemoryControlSession(r *http.Request, key memory.ControlKey) error {
	return s.checks().MemoryControlSession(authority(r).principal, key)
}

func (s *Server) memorySourceEligibility(w http.ResponseWriter, r *http.Request) {
	var input core.MemoryEligibilityRequest
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	key := memory.ControlKey{Workspace: input.Workspace, SessionID: string(input.SessionID)}
	if err := s.authorizeMemoryControlSession(r, key); err != nil {
		writeError(w, err)
		return
	}
	result, err := s.Engine.MemorySourceEligibility(r.Context(), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
