package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
)

func (s *Server) listLSP(w http.ResponseWriter, r *http.Request) {
	p := authority(r).principal
	visible := make([]lsp.Server, 0)
	for _, server := range s.Engine.LSP.List() {
		if workspaceAllowed(p, server.Request.Workspace) && p.Descriptor().GoalID == "" {
			visible = append(visible, server)
		}
	}
	writeJSON(w, http.StatusOK, visible)
}

func (s *Server) startLSP(w http.ResponseWriter, r *http.Request) {
	var request lsp.StartRequest
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, err)
		return
	}
	if err := s.Engine.CheckExecutionWorkspace(request.Workspace); err != nil {
		writeError(w, err)
		return
	}
	server, err := s.Engine.LSP.Start(r.Context(), request)
	if err != nil && server.ID == "" {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, server)
}

func (s *Server) getLSP(w http.ResponseWriter, r *http.Request) {
	server, err := s.Engine.LSP.Snapshot(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, server)
}

func (s *Server) stopLSP(w http.ResponseWriter, r *http.Request) {
	if err := s.Engine.LSP.Stop(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	s.getLSP(w, r)
}

func (s *Server) queryLSP(w http.ResponseWriter, r *http.Request) {
	var request lsp.QueryRequest
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, err)
		return
	}
	result, err := s.Engine.LSP.Query(r.Context(), r.PathValue("id"), request)
	if err != nil && result.ServerID == "" {
		writeError(w, err)
		return
	}
	reply := core.LSPQueryReply{Result: result}
	if err != nil {
		reply.Error = err.Error()
	}
	writeJSON(w, http.StatusOK, reply)
}
