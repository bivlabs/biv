package server

import (
	"net/http"
	"strconv"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) workAccess(r *http.Request) core.WorkAccess {
	return s.checks().WorkAccess(authority(r).principal)
}

func (s *Server) pendingWork(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil {
			writeError(w, &core.WorkDispositionError{Code: "work_disposition_invalid", Message: "Pending-work limit must be an integer from 1 to 200."})
			return
		}
		limit = value
	}
	result, err := s.Engine.PendingWork(r.Context(), r.URL.Query().Get("workspace"), limit,
		r.URL.Query().Get("cursor"), s.workAccess(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
