package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/processes"
)

func (s *Server) secretPrompt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	prompt, err := s.Engine.Processes.SecretPrompt(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, prompt)
}

func (s *Server) secretInput(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input processes.SecretInput
	defer func() { clear(input.Data) }()
	if err := decodeBodyLimit(w, r, &input, 8<<10); err != nil {
		writeError(w, processes.ErrInvalid)
		return
	}
	event, err := s.Engine.Processes.SendSecret(r.Context(), r.PathValue("id"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}

func (s *Server) secretReceipt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	event, err := s.Engine.Processes.SecretReceipt(r.PathValue("id"), r.PathValue("request"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, event)
}
