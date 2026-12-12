package server

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/observation"
)

func (s *Server) usage(w http.ResponseWriter, r *http.Request) {
	q := core.UsageSpanQuery{Workspace: r.URL.Query().Get("workspace"), Now: time.Now()}
	var err error
	if days := r.URL.Query().Get("days"); days != "" {
		if q.Days, err = strconv.Atoi(days); err != nil || q.Days == 0 {
			writeError(w, fmt.Errorf("%w: days must be 1 to 35", core.ErrInvalid))
			return
		}
	}
	report, err := s.Engine.Usage(r.Context(), q)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) resources(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("workspace")
	if !filepath.IsAbs(path) {
		writeError(w, fmt.Errorf("%w: absolute workspace required", core.ErrInvalid))
		return
	}
	writeJSON(w, http.StatusOK, observation.Collect(r.Context(), filepath.Clean(path)))
}
