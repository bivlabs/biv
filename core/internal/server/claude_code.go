package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
)

type ClaudeCodeRoute interface {
	Status(context.Context) claudecode.Status
	Enable(ctx context.Context, executable string, acceptTerms bool) (claudecode.Status, error)
	Disable(context.Context) (claudecode.Status, error)
	Login() provider.OwnLogin
}

type ClaudeCodeChange struct {
	Enabled     *bool  `json:"enabled"`
	Executable  string `json:"executable,omitempty"`
	AcceptTerms bool   `json:"accept_terms,omitempty"`
}

var errOwnLogin = errors.New("the Claude subscription signs in through your own Claude Code; `biv-core claude-code status` shows how")

func claudeSubscription(name provider.Name, mode provider.AuthMode) bool {
	return name == provider.Anthropic && mode == provider.OAuth
}

func (s *Server) ownLogin(name provider.Name) provider.OwnLogin {
	if name != provider.Anthropic || s.ClaudeCode == nil {
		return nil
	}
	return s.ClaudeCode.Login()
}

func (s *Server) claudeCodeStatus(w http.ResponseWriter, r *http.Request) {
	if s.ClaudeCode == nil {
		writeError(w, core.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, s.ClaudeCode.Status(r.Context()))
}

func (s *Server) changeClaudeCode(w http.ResponseWriter, r *http.Request) {
	if s.ClaudeCode == nil {
		writeError(w, core.ErrNotFound)
		return
	}
	var input ClaudeCodeChange
	if decodeBody(w, r, &input) != nil || input.Enabled == nil || !*input.Enabled && (input.Executable != "" || input.AcceptTerms) {
		writeError(w, core.ErrInvalid)
		return
	}
	var status claudecode.Status
	var err error
	if *input.Enabled {
		status, err = s.ClaudeCode.Enable(r.Context(), input.Executable, input.AcceptTerms)
	} else {
		status, err = s.ClaudeCode.Disable(r.Context())
	}
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}
