package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/authflow"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func (s *Server) loginAuthority(w http.ResponseWriter, r *http.Request) bool {
	if !authority(r).principal.HasGrant(control.ManageGrant) {
		writeError(w, control.ErrForbidden)
		return false
	}
	if s.Logins == nil {
		writeError(w, core.ErrClosed)
		return false
	}
	return true
}

func (s *Server) startLogin(w http.ResponseWriter, r *http.Request) {
	if !s.loginAuthority(w, r) {
		return
	}
	var input struct {
		RequestID            string        `json:"request_id"`
		Provider             provider.Name `json:"provider"`
		ExpectedAuthRevision *uint64       `json:"expected_auth_revision"`
		ClientID             string        `json:"client_id,omitempty"`
		OpenBrowser          bool          `json:"open_browser,omitempty"`
	}
	if decodeBody(w, r, &input) != nil || input.ExpectedAuthRevision == nil {
		writeError(w, core.ErrInvalid)
		return
	}
	clientID := authority(r).principal.Descriptor().ID
	if input.ClientID != "" && input.ClientID != clientID {
		writeError(w, control.ErrForbidden)
		return
	}
	if input.Provider == provider.Anthropic {
		writeError(w, errOwnLogin)
		return
	}
	info, err := s.Logins.Start(r.Context(), clientID, authflow.StartRequest{
		RequestID: input.RequestID, Provider: input.Provider, ExpectedAuthRevision: *input.ExpectedAuthRevision,
		ClientID: input.ClientID, OpenBrowser: input.OpenBrowser})
	if err != nil {
		writeLoginError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, info)
}

func (s *Server) loginStatus(w http.ResponseWriter, r *http.Request) {
	if !s.loginAuthority(w, r) {
		return
	}
	info, err := s.Logins.Info(r.Context(), r.PathValue("id"))
	if err != nil {
		writeLoginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) cancelLogin(w http.ResponseWriter, r *http.Request) {
	if !s.loginAuthority(w, r) {
		return
	}
	info, err := s.Logins.Cancel(r.Context(), r.PathValue("id"))
	if err != nil {
		writeLoginError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) loginEvents(w http.ResponseWriter, r *http.Request) {
	if !s.loginAuthority(w, r) {
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query["after"]) > 1 {
		writeError(w, core.ErrInvalid)
		return
	}
	var cursor uint64
	if values, exists := query["after"]; exists {
		cursor, err = strconv.ParseUint(values[0], 10, 64)
		if err != nil || strconv.FormatUint(cursor, 10) != values[0] {
			writeError(w, core.ErrInvalid)
			return
		}
	}
	id := r.PathValue("id")
	info, events, changed, err := s.Logins.Events(r.Context(), id, cursor)
	if err != nil {
		writeLoginError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	controller := http.NewResponseController(w)
	encoder := json.NewEncoder(w)
	for {
		for _, event := range events {
			if encoder.Encode(event) != nil {
				return
			}
			cursor = event.Sequence
		}
		if controller.Flush() != nil || info.State.Terminal() {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
			info, events, changed, err = s.Logins.Events(r.Context(), id, cursor)
			if err != nil {
				return
			}
		}
	}
}

func writeLoginError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, authflow.ErrInvalid), errors.Is(err, authflow.ErrUnsupported):
		err = errors.Join(core.ErrInvalid, err)
	case errors.Is(err, authflow.ErrNotFound):
		err = errors.Join(core.ErrNotFound, err)
	case errors.Is(err, authflow.ErrConflict), errors.Is(err, authflow.ErrActive),
		errors.Is(err, access.ErrRevisionConflict), errors.Is(err, access.ErrInUse):
		err = errors.Join(core.ErrConflict, err)
	case errors.Is(err, authflow.ErrClosed), errors.Is(err, authflow.ErrRecovery),
		errors.Is(err, authflow.ErrFull), errors.Is(err, access.ErrRecoveryRequired):
		err = errors.Join(core.ErrClosed, err)
	}
	writeError(w, err)
}
