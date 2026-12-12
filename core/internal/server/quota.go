package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

type quotaStatuses struct {
	Statuses []quota.Status `json:"statuses"`
}

func (s *Server) quotaStatus(w http.ResponseWriter, _ *http.Request) {
	statuses, err := s.Engine.Quota.List()
	if err != nil {
		writeError(w, err)
		return
	}
	if statuses == nil {
		statuses = []quota.Status{}
	}
	writeJSON(w, http.StatusOK, quotaStatuses{statuses})
}

func (s *Server) quotaQuery(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	status, err := s.Engine.QueryQuota(r.Context(), core.QuotaQuery{
		Provider: provider.Name(values.Get("provider")), Auth: provider.AuthMode(values.Get("auth"))})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}
