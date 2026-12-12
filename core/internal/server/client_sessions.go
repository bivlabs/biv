package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/control"
)

func (s *Server) registerClient(w http.ResponseWriter, r *http.Request) {
	var input control.Registration
	if err := decodeBodyLimit(w, r, &input, 16<<10); err != nil {
		writeError(w, control.ErrInvalid)
		return
	}
	result, err := s.Control.Register(authority(r).principal, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

func (s *Server) setupClient(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ClientName string `json:"client_name"`
	}
	if err := decodeBodyLimit(w, r, &input, 4<<10); err != nil {
		writeError(w, control.ErrInvalid)
		return
	}
	result, err := s.Control.SetupClient(authority(r).principal, input.ClientName)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) revokeClient(w http.ResponseWriter, r *http.Request) {
	if err := s.Control.Revoke(authority(r).principal, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ClientID string `json:"client_id"`
		Revoked  bool   `json:"revoked"`
	}{r.PathValue("id"), true})
}
