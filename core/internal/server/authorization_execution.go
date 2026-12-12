package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/service/access"
)

func (s *Server) checks() access.Checks {
	if s == nil {
		return access.Checks{}
	}
	return access.Checks{Engine: s.Engine}
}
func (s *Server) authorizeRunReference(r *http.Request, id core.RunID) error {
	return s.checks().RunReference(authority(r).principal, id)
}
