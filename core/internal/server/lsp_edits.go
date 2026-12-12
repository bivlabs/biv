package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) reviewLSPEdit(w http.ResponseWriter, r *http.Request) {
	var input core.LSPEditRequest
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	event, err := s.Engine.ReviewLSPEdit(r.Context(), core.RunID(r.PathValue("id")), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}

func (s *Server) decideLSPEdit(w http.ResponseWriter, r *http.Request) {
	var input core.LSPEditDecision
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	event, err := s.Engine.DecideLSPEdit(r.Context(), core.RunID(r.PathValue("id")), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}
