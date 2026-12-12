package protocol

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

type ClaudeCodeStatus struct {
	Installed     bool             `json:"installed"`
	Executable    string           `json:"executable,omitempty"`
	Version       string           `json:"version,omitempty"`
	Enabled       bool             `json:"enabled"`
	SignedIn      bool             `json:"signed_in"`
	Directory     string           `json:"directory,omitempty"`
	SignInCommand string           `json:"sign_in_command,omitempty"`
	SignIn        ClaudeCodeSignIn `json:"sign_in"`
	TermsNotice   string           `json:"terms_notice,omitempty"`
	TermsURL      string           `json:"terms_url,omitempty"`
	InstallURL    string           `json:"install_url,omitempty"`
}

type ClaudeCodeSignIn struct {
	Argv []string          `json:"argv,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
}

type ClaudeCodeChange struct {
	Enabled     bool   `json:"enabled"`
	AcceptTerms bool   `json:"accept_terms,omitempty"`
	Executable  string `json:"executable,omitempty"`
}

func (s ClaudeCodeStatus) Ready() bool { return s.Installed && s.Enabled && s.SignedIn }

func (s ClaudeCodeStatus) SignInProgram() ([]string, map[string]string, error) {
	argv := s.SignIn.Argv
	if len(argv) == 0 || argv[0] != s.Executable || !filepath.IsAbs(argv[0]) {
		return nil, nil, fmt.Errorf("%w: the sign-in program is not the Claude Code the engine found", ErrProtocol)
	}
	for k, v := range s.SignIn.Env {
		if k == "" || strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) {
			return nil, nil, fmt.Errorf("%w: the sign-in environment is malformed", ErrProtocol)
		}
	}
	return slices.Clone(argv), maps.Clone(s.SignIn.Env), nil
}
