package server

import (
	"net/http"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) modelScheduling(w http.ResponseWriter, r *http.Request) {
	workspace := r.URL.Query().Get("workspace")
	if workspace != "" && (!filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace) {
		writeError(w, core.ErrInvalid)
		return
	}
	writeJSON(w, http.StatusOK, s.Engine.ModelScheduling(workspace))
}
