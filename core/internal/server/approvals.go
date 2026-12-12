package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) listApprovals(w http.ResponseWriter, r *http.Request) {
	approvals, err := s.Engine.Approvals(core.RunID(r.PathValue("id")))
	if err != nil {
		writeError(w, err)
		return
	}
	pending := make([]core.ApprovalView, 0, 1)
	for _, approval := range approvals {
		if approval.State == "pending" || approval.State == "expired" {
			pending = append(pending, approval)
		}
	}
	writeJSON(w, http.StatusOK, pending)
}

func (s *Server) decideApproval(w http.ResponseWriter, r *http.Request) {
	var decision core.ApprovalDecision
	if err := decodeBody(w, r, &decision); err != nil {
		writeError(w, err)
		return
	}
	event, err := s.Engine.DecideApproval(r.Context(), core.RunID(r.PathValue("id")), decision)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}
