package server

import (
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) importSession(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	input := core.SessionImportRequest{RequestID: query.Get("request_id"), Workspace: query.Get("workspace"),
		File: query.Get("file")}
	if err := stampClient(r, &input.ClientID); err != nil {
		writeError(w, err)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, core.SessionImportMaxBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			err = fmt.Errorf("%w: the file exceeds %d bytes", core.ErrInvalid, core.SessionImportMaxBytes)
		}
		writeError(w, err)
		return
	}
	input.Data = data
	run, err := s.Engine.ImportSession(r.Context(), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, run)
}
