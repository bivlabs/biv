package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) sessionLabels(w http.ResponseWriter, r *http.Request) {
	labels, err := s.Engine.SessionLabels(r.URL.Query().Get("workspace"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, labels)
}

func (s *Server) changeSessionLabel(w http.ResponseWriter, r *http.Request) {
	var input core.SessionLabelChange
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	event, err := s.Engine.ChangeSessionLabel(r.Context(), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}
