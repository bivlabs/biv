package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/drafts"
)

func (s *Server) getDraft(w http.ResponseWriter, r *http.Request) {
	record, err := s.Engine.Drafts.Get(r.Context(), drafts.Key{
		Workspace: r.URL.Query().Get("workspace"), SessionID: r.URL.Query().Get("session_id")})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, record)
}

func (s *Server) putDraft(w http.ResponseWriter, r *http.Request) {
	var change drafts.Change
	if err := decodeBody(w, r, &change); err != nil {
		writeError(w, err)
		return
	}
	receipt, err := s.Engine.SaveDraft(r.Context(), change)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}
