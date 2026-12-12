package server

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) startShell(w http.ResponseWriter, r *http.Request) {
	var input core.ShellRequest
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	record, err := s.Engine.StartShell(r.Context(), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, record)
}

func (s *Server) pastInputs(w http.ResponseWriter, r *http.Request) {
	limit := core.DefaultPastInputs
	if raw := r.URL.Query().Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > core.MaxPastInputs {
			writeError(w, fmt.Errorf("%w: limit must be 1..%d", core.ErrInvalid, core.MaxPastInputs))
			return
		}
		limit = value
	}
	p := authority(r).principal
	inputs, err := s.Engine.PastInputs(func(run core.Run) bool { return s.runAllowed(p, run) }, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Inputs []core.PastInput `json:"inputs"`
	}{inputs})
}

func (s *Server) interruptSession(w http.ResponseWriter, r *http.Request) { s.recall(w, r, true) }

func (s *Server) dequeueSession(w http.ResponseWriter, r *http.Request) { s.recall(w, r, false) }

func (s *Server) recall(w http.ResponseWriter, r *http.Request, stop bool) {
	var input core.Recall
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	receipt, err := s.Engine.Recall(r.Context(), input, stop)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

func (s *Server) quitWorkspace(w http.ResponseWriter, r *http.Request) {
	var input core.Quit
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	input.ClientID = callerClient(r)
	receipt, err := s.Engine.Quit(r.Context(), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}
