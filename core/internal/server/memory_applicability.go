package server

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
)

func applicabilityHTTPError(code, message string) error {
	return &core.MemoryApplicabilityError{Code: "memory_applicability_" + code, Message: message}
}

func (s *Server) authorizeMemoryApplicability(r *http.Request, key memory.ControlKey, write bool) error {
	return s.checks().MemoryApplicability(authority(r).principal, key, write)
}
func (s *Server) applicabilityAccess(r *http.Request) core.MemoryApplicabilityAccess {
	return s.checks().ApplicabilityAccess(r.Context(), authority(r).principal)
}

func (s *Server) getMemoryApplicability(w http.ResponseWriter, r *http.Request) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, applicabilityHTTPError("invalid", "The shared-memory query is invalid."))
		return
	}
	for key, values := range values {
		switch key {
		case "workspace", "session_id", "id", "local_uid", "local_revision", "limit", "cursor":
		default:
			writeError(w, applicabilityHTTPError("invalid", "The shared-memory query has an unknown field."))
			return
		}
		if len(values) != 1 || values[0] == "" {
			writeError(w, applicabilityHTTPError("invalid", "The shared-memory query has an empty or duplicate field."))
			return
		}
	}
	query := core.MemoryApplicabilityQuery{ControlKey: memory.ControlKey{Workspace: values.Get("workspace"), SessionID: values.Get("session_id")},
		ID: values.Get("id"), LocalUID: values.Get("local_uid"), Cursor: values.Get("cursor")}
	if text := values.Get("local_revision"); text != "" {
		query.LocalRevision, err = strconv.ParseUint(text, 10, 64)
		if err != nil || query.LocalRevision == 0 {
			writeError(w, applicabilityHTTPError("invalid", "Choose a positive local revision."))
			return
		}
	}
	if text := values.Get("limit"); text != "" {
		query.Limit, err = strconv.Atoi(text)
		if err != nil || query.Limit < 1 || query.Limit > 200 {
			writeError(w, applicabilityHTTPError("invalid", "The page limit must be between 1 and 200."))
			return
		}
	}
	if err := s.authorizeMemoryApplicability(r, query.ControlKey, false); err != nil {
		writeError(w, err)
		return
	}
	list, err := s.Engine.ListMemoryApplicability(r.Context(), query, s.applicabilityAccess(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) changeMemoryApplicability(w http.ResponseWriter, r *http.Request) {
	var change core.MemoryApplicabilityChange
	if err := decodeBody(w, r, &change); err != nil {
		var typed *core.MemoryApplicabilityError
		if !errors.As(err, &typed) && !errors.Is(err, control.ErrUnauthorized) && !errors.Is(err, control.ErrExpired) && !errors.Is(err, control.ErrRevoked) {
			err = applicabilityHTTPError("invalid", "The shared-memory action has an invalid body.")
		}
		writeError(w, err)
		return
	}
	if err := s.authorizeMemoryApplicability(r, change.ControlKey, true); err != nil {
		writeError(w, err)
		return
	}
	receipt, err := s.Engine.ChangeMemoryApplicability(r.Context(), change, s.applicabilityAccess(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}
