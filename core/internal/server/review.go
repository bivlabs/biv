package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) review(w http.ResponseWriter, r *http.Request) {
	var request core.ReviewRequest
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, err)
		return
	}
	event, err := s.Engine.Review(r.Context(), core.RunID(r.PathValue("id")), request)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}

func (s *Server) accept(w http.ResponseWriter, r *http.Request) {
	var request core.AcceptanceRequest
	if err := decodeBody(w, r, &request); err != nil {
		writeError(w, err)
		return
	}
	event, err := s.Engine.Accept(r.Context(), core.RunID(r.PathValue("id")), request)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}
