package server

import (
	"errors"
	"net/http"

	"github.com/bivlabs/biv/core/internal/browser"
)

func (s *Server) diagnosticSkills(r *http.Request) DiagnosticCheck {
	check := DiagnosticCheck{ID: "skills", Status: "not_checked", Reason: "core_unavailable",
		Remedy: "Select an available execution service."}
	if s.Engine == nil {
		return check
	}
	entries, err := s.Engine.Skills.List(r.Context(), r.URL.Query().Get("workspace"), "all")
	if err != nil {
		check.Status, check.Reason = "error", "skill_catalog_unavailable"
		check.Remedy = "Inspect the selected workspace, user and pack skill roots; diagnostics does not change them."
		return check
	}
	counts := &DiagnosticCounts{Total: len(entries)}
	for _, entry := range entries {
		if entry.Available {
			counts.Available++
		} else {
			counts.Unavailable++
		}
	}
	check.Observed.Counts = counts
	check.Status, check.Reason, check.Remedy = "ok", "skill_catalog_read", ""
	switch {
	case counts.Unavailable > 0:
		check.Status, check.Reason = "warning", "skills_unavailable"
		check.Remedy = "Inspect unavailable skill entries before selecting their exact revisions."
	case counts.Total == 0:
		check.Status, check.Reason = "warning", "no_skills_found"
		check.Remedy = "Inspect the supported skill roots if this task needs a skill."
	}
	return check
}

func (s *Server) diagnosticLSP(workspace string) DiagnosticCheck {
	check := DiagnosticCheck{ID: "lsp", Status: "not_checked", Reason: "lsp_unavailable",
		Remedy: "Select an execution service with a language-server manager."}
	if s.Engine == nil || s.Engine.LSP == nil {
		return check
	}
	counts := &DiagnosticCounts{}
	for _, entry := range s.Engine.LSP.List() {
		if entry.Request.Workspace != workspace {
			continue
		}
		counts.Total++
		if entry.State == "running" {
			counts.Available++
		} else {
			counts.Unavailable++
		}
	}
	check.Observed.Counts = counts
	switch {
	case counts.Total == 0:
		check.Reason = "no_language_servers"
		check.Remedy = "Explicitly start and select a language server if this task needs one; diagnostics starts none."
	case counts.Unavailable > 0:
		check.Status, check.Reason = "warning", "language_servers_not_running"
		check.Remedy = "Inspect the selected workspace's language-server states before issuing a query."
	default:
		check.Status, check.Reason, check.Remedy = "ok", "language_servers_running", ""
	}
	return check
}

func (s *Server) diagnosticBrowser() DiagnosticCheck {
	check := DiagnosticCheck{ID: "browser", Status: "not_checked", Reason: "browser_unavailable",
		Remedy: "Select an execution service with browser support."}
	if s.Engine == nil || s.Engine.Browser == nil {
		return check
	}
	state, err := s.Engine.Browser.Inspect()
	check.Observed.Configured, check.Observed.Executable = &state.Configured, &state.Executable
	switch {
	case errors.Is(err, browser.ErrNotConfigured):
		check.Status, check.Reason = "warning", "browser_not_configured"
		check.Remedy = "Ask the service operator to configure Chromium if this task needs rendered pages."
	case err != nil:
		check.Status, check.Reason = "error", "browser_configuration_unavailable"
		check.Remedy = "Ask the service operator to inspect browser configuration and executable availability."
	default:
		check.Status, check.Reason = "ok", "browser_executable_present"
		check.Remedy = "Configuration is readable and the executable exists; launch, rendering and website login were not tested."
	}
	return check
}
