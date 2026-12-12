package server

import (
	"net/http"
	"net/url"
)

const FailureReasonsFeature = "runtime.failure-reasons.v1"

const DiagnosticBodiesFeature = "runtime.diagnostic-bodies.v1"

const FailureSummaryFeature = "runtime.failure-summary.v1"

func (s *Server) diagnosticBody(w http.ResponseWriter, r *http.Request) {
	record, err := s.Engine.Diagnostics.Get(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, record)
}

func (s *Server) failureSummary(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query["day"]) > 1 {
		writeJSON(w, http.StatusBadRequest, struct {
			Error string `json:"error"`
		}{"failure summary takes at most one day"})
		return
	}
	summary, err := s.Engine.FailureSummary(query.Get("day"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}
