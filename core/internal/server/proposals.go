package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) proposalReports(w http.ResponseWriter, r *http.Request) {
	reports, err := s.Engine.ProposalReports(r.Context(), core.RunID(r.PathValue("id")))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, reports)
}

func (s *Server) recordProposals(w http.ResponseWriter, r *http.Request) {
	var input core.ProposalReport
	if err := decodeBodyLimit(w, r, &input, 192<<10); err != nil {
		writeError(w, err)
		return
	}
	event, err := s.Engine.RecordProposals(r.Context(), core.RunID(r.PathValue("id")), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}

func (s *Server) proposalInbox(w http.ResponseWriter, r *http.Request) {
	inbox, err := s.Engine.ProposalInbox(r.Context(), r.URL.Query().Get("workspace"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, inbox)
}

func (s *Server) changeProposalState(w http.ResponseWriter, r *http.Request) {
	var change core.ProposalStateChange
	if err := decodeBodyLimit(w, r, &change, 8<<10); err != nil {
		writeError(w, err)
		return
	}
	receipt, err := s.Engine.ChangeProposalState(r.Context(), change)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, receipt)
}
