package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) reviewGoalRecovery(w http.ResponseWriter, r *http.Request) {
	var input core.GoalRecoveryRequest
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	review, err := s.Engine.ReviewGoal(r.Context(), r.PathValue("id"), input, s.goalRecoveryAccess(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, review)
}

func (s *Server) goalRecoveryAccess(r *http.Request) core.GoalRecoveryAccess {
	principal := authority(r).principal
	access := core.GoalRecoveryAccess{Commit: principal.Commit}
	if principal.IsOperator() {
		return access
	}
	access.Run = func(id core.RunID) bool {
		return s.authorizeRunReference(r, id) == nil
	}
	return access
}
