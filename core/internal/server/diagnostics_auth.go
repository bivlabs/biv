package server

import (
	"net/http"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
)

func (s *Server) diagnosticAuth(r *http.Request, observed time.Time) DiagnosticCheck {
	check := DiagnosticCheck{ID: "auth", Status: "not_checked", Reason: "auth_permission_required",
		Remedy: "Use a client authorized to read authentication status."}
	if !authority(r).principal.HasGrant("auth.read") {
		return check
	}
	if s.Access == nil {
		check.Reason, check.Remedy = "auth_metadata_unavailable", "Select a service with authentication metadata available."
		return check
	}
	check.Status, check.Reason, check.Remedy = "ok", "stored_auth_metadata", ""
	configured := 0
	for _, name := range []provider.Name{provider.OpenAI, provider.Anthropic} {
		for _, mode := range []provider.AuthMode{provider.OAuth, provider.APIKey} {
			entry := DiagnosticAuth{Provider: string(name), Mode: string(mode), State: "not_checked"}
			if claudeSubscription(name, mode) {
				entry = s.diagnosticClaudeCode(r, entry)
				switch {
				case *entry.Configured:
					configured++
				case entry.State == access.ReauthRequired:
					check.Status, check.Reason = "error", "auth_action_required"
				}
				check.Observed.Authentication = append(check.Observed.Authentication, entry)
				continue
			}
			snapshot, err := s.Access.Inspect(r.Context(), name, mode)
			if err != nil {
				check.Status, check.Reason = "error", "auth_metadata_unavailable"
			} else {
				entry.Configured = &snapshot.Configured
				entry.State, entry.ExpiresAt, entry.LastVerifiedAt = snapshot.AuthState, snapshot.ExpiresAt, snapshot.LastVerifiedAt
				if snapshot.Configured {
					configured++
				}
				switch {
				case snapshot.AuthState == access.RecoveryRequired || snapshot.AuthState == access.ReauthRequired:
					check.Status, check.Reason = "error", "auth_action_required"
				case snapshot.Configured && check.Status != "error":
					if snapshot.ExpiresAt != nil && !snapshot.ExpiresAt.After(observed) {
						check.Status, check.Reason = "warning", "auth_refresh_not_attempted"
					} else if snapshot.AuthState == access.Unverified {
						check.Status, check.Reason = "warning", "auth_unverified"
					}
				}
			}
			check.Observed.Authentication = append(check.Observed.Authentication, entry)
		}
	}
	if configured == 0 && check.Status != "error" {
		check.Status, check.Reason = "warning", "auth_not_configured"
	}
	if check.Status != "ok" {
		check.Remedy = "Inspect the intended route in authentication controls; diagnostics never logs in, refreshes or changes accounts."
	}
	return check
}

func (s *Server) diagnosticClaudeCode(r *http.Request, entry DiagnosticAuth) DiagnosticAuth {
	configured := false
	entry.Configured, entry.Route, entry.State = &configured, DiagnosticClaudeCodeRoute, access.NotConfigured
	if s.ClaudeCode == nil {
		return entry
	}
	status := s.ClaudeCode.Status(r.Context())
	entry.ClaudeCode = &DiagnosticClaudeCode{Installed: status.Installed, Enabled: status.Enabled, SignedIn: status.SignedIn}
	if status.Enabled {
		configured = status.Installed && status.SignedIn
		entry.State = access.ReauthRequired
		if configured {
			entry.State = access.Unverified
		}
	}
	return entry
}
