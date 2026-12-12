package client

import (
	"slices"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

var diagnosticRules = map[string]struct{ ids, statuses, remedy string }{
	"serving":                           {"runtime.connection", "ok", ""},
	"advertised_protocol":               {"runtime.protocol", "ok", ""},
	"no_recovery_hold":                  {"runtime.configuration", "ok", ""},
	"workspace_execution_held":          {"runtime.configuration", "error", "Ask the service operator to inspect recovery; this observation does not repair or replay work."},
	"core_unavailable":                  {"runtime.configuration skills", "not_checked", "Select an available execution service."},
	"directory_present":                 {"workspace", "ok", ""},
	"workspace_unavailable":             {"workspace", "error", "Select an existing accessible directory on the execution service's machine."},
	"not_selected":                      {"auth skills lsp browser", "not_checked", "Select this feature to inspect its local readiness."},
	"auth_permission_required":          {"auth", "not_checked", "Use a client authorized to read authentication status."},
	"auth_metadata_unavailable":         {"auth", "not_checked error", "Select a service with authentication metadata available."},
	"stored_auth_metadata":              {"auth", "ok", ""},
	"auth_action_required":              {"auth", "error", "Inspect the intended route in authentication controls; diagnostics never logs in, refreshes or changes accounts."},
	"auth_refresh_not_attempted":        {"auth", "warning", "Inspect the intended route in authentication controls; diagnostics never logs in, refreshes or changes accounts."},
	"auth_unverified":                   {"auth", "warning", "Inspect the intended route in authentication controls; diagnostics never logs in, refreshes or changes accounts."},
	"auth_not_configured":               {"auth", "warning", "Inspect the intended route in authentication controls; diagnostics never logs in, refreshes or changes accounts."},
	"skill_catalog_unavailable":         {"skills", "error", "Inspect the selected workspace and user skill roots; diagnostics does not change them."},
	"skill_catalog_read":                {"skills", "ok", ""},
	"skills_unavailable":                {"skills", "warning", "Inspect unavailable skill entries before selecting their exact revisions."},
	"no_skills_found":                   {"skills", "warning", "Inspect the supported skill roots if this task needs a skill."},
	"lsp_unavailable":                   {"lsp", "not_checked", "Select an execution service with a language-server manager."},
	"no_language_servers":               {"lsp", "not_checked", "Explicitly start and select a language server if this task needs one; diagnostics starts none."},
	"language_servers_not_running":      {"lsp", "warning", "Inspect the selected workspace's language-server states before issuing a query."},
	"language_servers_running":          {"lsp", "ok", ""},
	"browser_unavailable":               {"browser", "not_checked", "Select an execution service with browser support."},
	"browser_not_configured":            {"browser", "warning", "Ask the service operator to configure Chromium if this task needs rendered pages."},
	"browser_configuration_unavailable": {"browser", "error", "Ask the service operator to inspect browser configuration and executable availability."},
	"browser_executable_present":        {"browser", "ok", "Configuration is readable and the executable exists; launch, rendering and website login were not tested."},
}

func validateDiagnosticReport(report *protocol.DiagnosticReport, workspace string, features []string, info protocol.RuntimeInfo) bool {
	ids := []string{"runtime.connection", "runtime.protocol", "runtime.configuration", "workspace", "auth", "skills", "lsp", "browser"}
	if report.ObservedAt.IsZero() || report.Workspace != workspace || report.SelectedFeatures == nil ||
		!slices.Equal(report.SelectedFeatures, features) || len(report.Checks) != len(ids) {
		return false
	}
	seen := make(map[string]bool)
	for i := range report.Checks {
		check := &report.Checks[i]
		rule, known := diagnosticRules[check.Reason]
		if !known || !slices.Contains(ids, check.ID) || seen[check.ID] ||
			!slices.Contains(strings.Fields(rule.ids), check.ID) || !slices.Contains(strings.Fields(rule.statuses), check.Status) {
			return false
		}
		seen[check.ID] = true
		if slices.Contains(ids[4:], check.ID) && (check.Reason == "not_selected") == slices.Contains(features, check.ID) {
			return false
		}
		check.Remedy = rule.remedy
		if check.Reason == "auth_metadata_unavailable" && check.Status == "error" {
			check.Remedy = "Inspect the intended route in authentication controls; diagnostics never logs in, refreshes or changes accounts."
		}
		observation := check.Observed
		check.Observed = protocol.DiagnosticObservation{}
		switch check.ID {
		case "runtime.connection":
			if observation.State != "serving" || !diagnosticIdentifier(observation.InstanceID) ||
				info.InstanceID != "" && observation.InstanceID != info.InstanceID {
				return false
			}
			check.Observed.State, check.Observed.InstanceID = observation.State, observation.InstanceID
		case "runtime.protocol":
			if observation.ProtocolVersion != 1 || !slices.Contains(observation.RuntimeFeatures, protocol.DiagnosticsFeature) ||
				len(observation.RuntimeFeatures) > 128 {
				return false
			}
			for _, feature := range observation.RuntimeFeatures {
				if !diagnosticIdentifier(feature) {
					return false
				}
			}
			check.Observed.ProtocolVersion, check.Observed.RuntimeFeatures = observation.ProtocolVersion, observation.RuntimeFeatures
		case "runtime.configuration":
			want := map[string]string{"no_recovery_hold": "no_recovery_hold", "workspace_execution_held": "held", "core_unavailable": ""}[check.Reason]
			if observation.State != want {
				return false
			}
			check.Observed.State = observation.State
		case "workspace":
			want := "directory"
			if check.Status == "error" {
				want = "unavailable"
			}
			if observation.State != want {
				return false
			}
			check.Observed.State = observation.State
		case "auth":
			if check.Status == "not_checked" {
				if len(observation.Authentication) != 0 {
					return false
				}
				break
			}
			if len(observation.Authentication) != 4 {
				return false
			}
			routes := make(map[string]bool)
			for _, route := range observation.Authentication {
				key := route.Provider + "/" + route.Mode
				if protocol.ValidateAuthRoute(route.Provider, route.Mode) != nil || routes[key] ||
					!slices.Contains([]string{"not_checked", "not_configured", "unverified", "refresh_verified", "reauth_required", "recovery_required"}, route.State) ||
					(route.Configured == nil) != (route.State == "not_checked") {
					return false
				}
				routes[key] = true
			}
			check.Observed.Authentication = observation.Authentication
		case "skills", "lsp":
			counts := observation.Counts
			needsCounts := slices.Contains([]string{"skill_catalog_read", "skills_unavailable", "no_skills_found", "no_language_servers", "language_servers_not_running", "language_servers_running"}, check.Reason)
			if (counts != nil) != needsCounts {
				return false
			}
			if counts != nil && (counts.Total < 0 || counts.Available < 0 || counts.Available > counts.Total ||
				counts.Unavailable != counts.Total-counts.Available) {
				return false
			}
			check.Observed.Counts = counts
		case "browser":
			if check.Status != "not_checked" {
				if observation.Configured == nil || observation.Executable == nil {
					return false
				}
				check.Observed.Configured, check.Observed.Executable = observation.Configured, observation.Executable
			}
		}
	}
	return true
}

func diagnosticIdentifier(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	return strings.IndexFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-')
	}) < 0
}
