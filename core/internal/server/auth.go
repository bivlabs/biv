package server

import (
	"net/http"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type AuthEntry struct {
	Provider           provider.Name     `json:"provider"`
	Mode               provider.AuthMode `json:"mode"`
	Configured         bool              `json:"configured"`
	BindingID          string            `json:"binding_id,omitempty"`
	SignInCommand      string            `json:"sign_in_command,omitempty"`
	Code               string            `json:"code,omitempty"`
	Revision           uint64            `json:"revision"`
	AuthState          string            `json:"auth_state"`
	ExpiresAt          *time.Time        `json:"expires_at,omitempty"`
	LastVerifiedAt     *time.Time        `json:"last_verified_at,omitempty"`
	AffectedActiveWork *int              `json:"affected_active_work_count,omitempty"`
}

type AuthSave struct {
	RequestID            string              `json:"request_id"`
	ExpectedAuthRevision *uint64             `json:"expected_auth_revision"`
	Provider             provider.Name       `json:"provider"`
	Credential           provider.Credential `json:"credential"`
}

type AuthDelete struct {
	RequestID            string  `json:"request_id"`
	ExpectedAuthRevision *uint64 `json:"expected_auth_revision"`
}

type AuthRefresh struct {
	BindingID            string  `json:"binding_id"`
	ExpectedAuthRevision *uint64 `json:"expected_auth_revision"`
}

type AuthRefreshReceipt struct {
	Provider  provider.Name     `json:"provider"`
	Mode      provider.AuthMode `json:"mode"`
	Refreshed bool              `json:"refreshed"`
	ExpiresAt *time.Time        `json:"expires_at"`
	BindingID string            `json:"binding_id"`
	Revision  uint64            `json:"revision"`
}

func (s *Server) authRefresh(w http.ResponseWriter, r *http.Request) {
	name := provider.Name(r.PathValue("provider"))
	if !validAuth(name, provider.OAuth) {
		writeError(w, core.ErrInvalid)
		return
	}
	if claudeSubscription(name, provider.OAuth) {
		writeError(w, errOwnLogin)
		return
	}
	var input AuthRefresh
	if decodeBody(w, r, &input) != nil || input.ExpectedAuthRevision == nil || input.BindingID == "" {
		writeError(w, core.ErrInvalid)
		return
	}
	state, err := s.Access.Status(r.Context(), name, provider.OAuth)
	if err != nil {
		writeError(w, err)
		return
	}
	if state.Revision != *input.ExpectedAuthRevision || state.BindingID != input.BindingID {
		writeError(w, access.ErrRevisionConflict)
		return
	}
	credential, err := s.Access.Refresh(r.Context(), name, provider.Credential{Mode: provider.OAuth, BindingID: input.BindingID})
	if err != nil {
		writeError(w, err)
		return
	}
	receipt := AuthRefreshReceipt{Provider: name, Mode: provider.OAuth, Refreshed: true,
		BindingID: credential.BindingID, Revision: state.Revision}
	if !credential.ExpiresAt.IsZero() {
		receipt.ExpiresAt = &credential.ExpiresAt
	}
	writeJSON(w, http.StatusOK, receipt)
}

func validAuth(name provider.Name, mode provider.AuthMode) bool {
	return (name == provider.OpenAI || name == provider.Anthropic) &&
		(mode == provider.APIKey || mode == provider.OAuth)
}

func (s *Server) authStatus(w http.ResponseWriter, r *http.Request) {
	if s.Access == nil {
		writeError(w, access.ErrClosed)
		return
	}
	entries := make([]AuthEntry, 0, 4)
	for _, name := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
			var state access.Snapshot
			var signIn, code string
			if claudeSubscription(name, mode) {
				state = access.Snapshot{Provider: name, Mode: mode, AuthState: "not_configured"}
				code = "claude_code_route_off"
				if own := s.ownLogin(name); own != nil {
					signIn, code = own.SignInCommand(), ""
					binding, loginErr := own.Login(r.Context())
					state = access.Snapshot{Provider: name, Mode: mode, Configured: loginErr == nil, BindingID: binding, AuthState: "unverified"}
					if loginErr != nil {
						state.AuthState = "reauth_required"
					}
				}
			} else {
				var err error
				if state, err = s.Access.Status(r.Context(), name, mode); err != nil {
					writeError(w, err)
					return
				}
			}
			entry := AuthEntry{Provider: name, Mode: mode, Configured: state.Configured, SignInCommand: signIn, Code: code,
				BindingID: state.BindingID, Revision: state.Revision, AuthState: state.AuthState,
				ExpiresAt: state.ExpiresAt, LastVerifiedAt: state.LastVerifiedAt}
			if authority(r).principal.HasGrant(control.ManageGrant) {
				count := state.ActiveUses
				entry.AffectedActiveWork = &count
			}
			entries = append(entries, entry)
		}
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) authSave(w http.ResponseWriter, r *http.Request) {
	var input AuthSave
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, core.ErrInvalid)
		return
	}
	if input.ExpectedAuthRevision == nil || !validAuth(input.Provider, input.Credential.Mode) || input.Credential.AccessToken == "" {
		writeError(w, core.ErrInvalid)
		return
	}
	if claudeSubscription(input.Provider, input.Credential.Mode) {
		writeError(w, errOwnLogin)
		return
	}
	receipt, err := s.Access.Change(r.Context(), access.ChangeInput{RequestID: input.RequestID, Provider: input.Provider,
		Mode: input.Credential.Mode, ExpectedRevision: *input.ExpectedAuthRevision, Operation: access.Set, Credential: input.Credential})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

func (s *Server) authDelete(w http.ResponseWriter, r *http.Request) {
	name, mode := provider.Name(r.PathValue("provider")), provider.AuthMode(r.PathValue("mode"))
	if !validAuth(name, mode) {
		writeError(w, core.ErrInvalid)
		return
	}
	if claudeSubscription(name, mode) {
		writeError(w, errOwnLogin)
		return
	}
	var input AuthDelete
	if decodeBody(w, r, &input) != nil || input.ExpectedAuthRevision == nil {
		writeError(w, core.ErrInvalid)
		return
	}
	receipt, err := s.Access.Change(r.Context(), access.ChangeInput{RequestID: input.RequestID, Provider: name,
		Mode: mode, ExpectedRevision: *input.ExpectedAuthRevision, Operation: access.Delete})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

func (s *Server) authChangeReceipt(w http.ResponseWriter, r *http.Request) {
	receipt, found, err := s.Access.LookupChange(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !found {
		writeError(w, core.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}
