package server

import (
	"fmt"
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/service"
)

func (s *Server) sessionRuns(id core.SessionID) []core.Run {
	return s.checks().SessionRuns(id)
}

func (s *Server) exportSession(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	if format != "markdown" && format != "jsonl" {
		writeError(w, fmt.Errorf("%w: format must be markdown or jsonl", core.ErrInvalid))
		return
	}
	id := core.SessionID(r.PathValue("id"))
	stream, err := service.PrepareExport(s.Engine, s.sessionRuns(id), id, format, w)
	if err != nil {
		writeError(w, err)
		return
	}
	ext, mime := ".jsonl", "application/x-ndjson"
	if format == "markdown" {
		ext, mime = ".md", "text/markdown; charset=utf-8"
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition", `attachment; filename="session-`+string(id)+ext+`"`)
	controller := http.NewResponseController(w)
	var flushErr error
	err = stream(r.Context(), func() error { flushErr = controller.Flush(); return flushErr })
	if err != nil && flushErr == nil && r.Context().Err() == nil {
		panic(http.ErrAbortHandler)
	}
}
