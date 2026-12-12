package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/server"
)

type diagnosticVault struct {
	presence, loads, saves, deletes, claudeOAuth atomic.Int32
	stale                                        bool
}

func (v *diagnosticVault) Configured(name provider.Name, mode provider.AuthMode) (bool, error) {
	v.presence.Add(1)
	if name == provider.Anthropic && mode == provider.OAuth {
		v.claudeOAuth.Add(1)
		return v.stale, nil
	}
	return !v.stale && name == provider.OpenAI && mode == provider.APIKey, nil
}
func (v *diagnosticVault) Load(context.Context, provider.Name, provider.AuthMode) (provider.Credential, error) {
	v.loads.Add(1)
	return provider.Credential{AccessToken: "private-value-must-not-load"}, nil
}
func (v *diagnosticVault) Save(context.Context, provider.Name, provider.Credential) error {
	v.saves.Add(1)
	return nil
}
func (v *diagnosticVault) Delete(context.Context, provider.Name, provider.AuthMode) error {
	v.deletes.Add(1)
	return nil
}

func TestDiagnosticsAuthHonorsItsGrantWithoutLoadingOrRefreshing(t *testing.T) {
	backend := &capabilityBackend{}
	f := newCapabilityFixture(t, backend)
	vault := &diagnosticVault{}
	manager := access.New(vault, nil)
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	f.host.Close()
	f.host = httptest.NewServer((&server.Server{Engine: f.engine, Access: manager, Control: f.store}).Handler())
	t.Cleanup(f.host.Close)
	for _, allowed := range []bool{false, true} {
		workspace := canonicalTestWorkspace(t)
		grants := []string{"read"}
		want := "not_checked"
		if allowed {
			grants, want = append(grants, "auth.read"), "warning"
		}
		reader := f.register(t, workspace, grants...)
		raw := f.call(t, reader.Token, http.MethodGet, "/v1/diagnostics?workspace="+url.QueryEscape(workspace), nil, http.StatusOK)
		var report server.DiagnosticReport
		if err := json.Unmarshal(raw, &report); err != nil {
			t.Fatal(err)
		}
		var auth server.DiagnosticCheck
		for _, check := range report.Checks {
			if check.ID == "auth" {
				auth = check
			}
		}
		if auth.Status != want {
			t.Fatalf("authentication grant=%v: %s", allowed, raw)
		}
		if !allowed && (len(auth.Observed.Authentication) != 0 || vault.presence.Load() != 0) {
			t.Fatal("workspace read authority exposed authentication metadata")
		}
		if allowed {
			if auth.Reason != "auth_unverified" || len(auth.Observed.Authentication) != 4 || vault.presence.Load() != 3 {
				t.Fatalf("configured did not remain separate from verified: %s", raw)
			}
			var found bool
			for _, entry := range auth.Observed.Authentication {
				if entry.Provider == "openai" && entry.Mode == "api-key" {
					found = entry.Configured != nil && *entry.Configured && entry.State == "unverified" && entry.LastVerifiedAt == nil
				}
			}
			if !found {
				t.Fatalf("public configured route was lost: %s", raw)
			}
		}
		if strings.Contains(string(raw), "private-value") || vault.loads.Load() != 0 || vault.saves.Load() != 0 ||
			vault.deletes.Load() != 0 || backend.calls.Load() != 0 {
			t.Fatal("diagnostics crossed from metadata into authentication or execution")
		}
	}
}

func TestDiagnosticsReportTheClaudeSubscriptionFromClaudeCodeNeverFromTheVault(t *testing.T) {
	type want struct {
		status, reason, state string
		configured            bool
		claudeCode            *server.DiagnosticClaudeCode
	}
	signedIn := claudecode.Status{Installed: true, Enabled: true, SignedIn: true}
	for name, tc := range map[string]struct {
		route *claudecode.Status
		want  want
	}{
		"no route":      {nil, want{"warning", "auth_not_configured", "not_configured", false, nil}},
		"route off":     {&claudecode.Status{Installed: true, SignedIn: true}, want{"warning", "auth_not_configured", "not_configured", false, &server.DiagnosticClaudeCode{Installed: true, SignedIn: true}}},
		"not installed": {&claudecode.Status{Enabled: true}, want{"error", "auth_action_required", "reauth_required", false, &server.DiagnosticClaudeCode{Enabled: true}}},
		"signed out":    {&claudecode.Status{Installed: true, Enabled: true}, want{"error", "auth_action_required", "reauth_required", false, &server.DiagnosticClaudeCode{Installed: true, Enabled: true}}},
		"signed in":     {&signedIn, want{"ok", "stored_auth_metadata", "unverified", true, &server.DiagnosticClaudeCode{Installed: true, Enabled: true, SignedIn: true}}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCapabilityFixture(t, &capabilityBackend{})
			vault := &diagnosticVault{stale: true}
			manager := access.New(vault, nil)
			t.Cleanup(func() {
				if err := manager.Close(); err != nil {
					t.Error(err)
				}
			})
			var route server.ClaudeCodeRoute
			if tc.route != nil {
				route = &switchRoute{status: *tc.route}
			}
			f.host.Close()
			f.host = httptest.NewServer((&server.Server{Engine: f.engine, Access: manager, Control: f.store, ClaudeCode: route}).Handler())
			t.Cleanup(f.host.Close)
			workspace := canonicalTestWorkspace(t)
			reader := f.register(t, workspace, "read", "auth.read")
			raw := f.call(t, reader.Token, http.MethodGet, "/v1/diagnostics?workspace="+url.QueryEscape(workspace), nil, http.StatusOK)
			var report server.DiagnosticReport
			if err := json.Unmarshal(raw, &report); err != nil {
				t.Fatal(err)
			}
			var auth server.DiagnosticCheck
			for _, check := range report.Checks {
				if check.ID == "auth" {
					auth = check
				}
			}
			if auth.Status != tc.want.status || auth.Reason != tc.want.reason {
				t.Fatalf("auth check: %s", raw)
			}
			routes := map[string]server.DiagnosticAuth{}
			for _, entry := range auth.Observed.Authentication {
				routes[entry.Provider+"/"+entry.Mode] = entry
			}
			if len(auth.Observed.Authentication) != 4 || len(routes) != 4 {
				t.Fatalf("clients check exactly the four provider/mode routes: %s", raw)
			}
			claude, ok := routes["anthropic/oauth"]
			if !ok || claude.Route != server.DiagnosticClaudeCodeRoute || claude.Configured == nil ||
				*claude.Configured != tc.want.configured || claude.State != tc.want.state {
				t.Fatalf("the Claude subscription is not reported from Claude Code: %s", raw)
			}
			if (claude.ClaudeCode == nil) != (tc.want.claudeCode == nil) ||
				claude.ClaudeCode != nil && *claude.ClaudeCode != *tc.want.claudeCode {
				t.Fatalf("Claude Code's installed, enabled and signed-in state went unreported: %s", raw)
			}
			if vault.claudeOAuth.Load() != 0 || vault.loads.Load() != 0 {
				t.Fatalf("diagnostics read the Claude login an earlier release stored: %s", raw)
			}
		})
	}
}
