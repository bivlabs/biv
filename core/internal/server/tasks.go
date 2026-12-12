package server

import (
	"net/http"
	"strconv"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) delegateTask(w http.ResponseWriter, r *http.Request) {
	var input core.TaskRequest
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	run, err := s.Engine.Delegate(r.Context(), core.RunID(r.PathValue("id")), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

func (s *Server) delegateTeam(w http.ResponseWriter, r *http.Request) {
	var input core.TeamRequest
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	receipt, err := s.Engine.DelegateTeam(r.Context(), core.RunID(r.PathValue("id")), input)
	if err != nil {
		writeJSON(w, http.StatusConflict, struct {
			Error   string           `json:"error"`
			Receipt core.TeamReceipt `json:"receipt"`
		}{err.Error(), receipt})
		return
	}
	writeJSON(w, http.StatusAccepted, receipt)
}

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	list, err := s.Engine.Tasks(core.RunID(r.PathValue("id")))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) taskStatus(w http.ResponseWriter, r *http.Request) {
	var wait bool
	if raw := r.URL.Query().Get("wait"); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			writeError(w, core.ErrInvalid)
			return
		}
		wait = value
	}
	result, err := s.Engine.TaskStatus(r.Context(), core.RunID(r.PathValue("id")), core.RunID(r.PathValue("task")), wait)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) cancelTask(w http.ResponseWriter, r *http.Request) {
	if err := s.Engine.CancelTask(r.Context(), core.RunID(r.PathValue("id")), core.RunID(r.PathValue("task"))); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		Requested bool `json:"cancel_requested"`
	}{true})
}

func (s *Server) messageTask(w http.ResponseWriter, r *http.Request) {
	var input core.TaskMessageRequest
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	receipt, err := s.Engine.MessageTask(r.Context(), core.RunID(r.PathValue("id")), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, receipt)
}
