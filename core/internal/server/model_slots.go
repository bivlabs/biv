package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/modelroster"
)

type modelSlots struct {
	Slots []modelroster.Slot `json:"slots"`
}

func (s *Server) modelSlots(w http.ResponseWriter, _ *http.Request) {
	slots, err := s.Engine.Roster.Slots()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, modelSlots{slots})
}

func (s *Server) putModelSlots(w http.ResponseWriter, r *http.Request) {
	var value modelSlots
	if err := decodeBodyLimit(w, r, &value, 64<<10); err != nil {
		writeError(w, err)
		return
	}
	slots, err := s.Engine.Roster.SetSlots(r.Context(), value.Slots)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, modelSlots{slots})
}
