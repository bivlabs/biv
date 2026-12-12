package server

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) workspacePaths(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	query := core.WorkspacePathQuery{Query: values.Get("query"), Prefix: values.Get("prefix"), Limit: core.DefaultWorkspacePaths}
	if values.Has("dir") {
		query.Folder, query.Dir, query.Limit = true, values.Get("dir"), core.MaxWorkspacePaths
	}
	if raw := values.Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > core.MaxWorkspacePaths {
			writeError(w, fmt.Errorf("%w: limit must be 1..%d", core.ErrInvalid, core.MaxWorkspacePaths))
			return
		}
		query.Limit = value
	}
	paths, err := s.Engine.WorkspacePaths(r.Context(), values.Get("workspace"), query)
	if err != nil {
		writeError(w, err)
		return
	}
	if paths == nil {
		paths = []core.WorkspacePath{}
	}
	writeJSON(w, http.StatusOK, struct {
		Paths []core.WorkspacePath `json:"paths"`
	}{paths})
}
