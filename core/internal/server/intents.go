package server

import (
	"net/http"
	"strconv"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
)

func (s *Server) listIntents(w http.ResponseWriter, r *http.Request) {
	records, err := s.Engine.Intents.List(r.Context(), r.URL.Query().Get("workspace"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, records)
}

func (s *Server) getIntent(w http.ResponseWriter, r *http.Request) {
	var revision uint64
	if value := r.URL.Query().Get("revision"); value != "" {
		var err error
		revision, err = strconv.ParseUint(value, 10, 64)
		if err != nil {
			writeError(w, core.ErrInvalid)
			return
		}
	}
	record, err := s.Engine.Intents.Get(r.Context(), r.URL.Query().Get("workspace"), r.PathValue("id"), revision)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, record)
}

func (s *Server) changeIntent(w http.ResponseWriter, r *http.Request) {
	var change intents.Change
	if err := decodeBodyLimit(w, r, &change, 128<<10); err != nil {
		writeError(w, err)
		return
	}
	record, err := s.Engine.Intents.Apply(r.Context(), change)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, record)
}
