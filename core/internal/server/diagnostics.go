package server

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const DiagnosticsFeature = "runtime.diagnostics.v1"

type DiagnosticReport struct {
	ObservedAt       time.Time         `json:"observed_at"`
	Workspace        string            `json:"workspace"`
	SelectedFeatures []string          `json:"selected_features"`
	Checks           []DiagnosticCheck `json:"checks"`
}

type DiagnosticCheck struct {
	ID       string                `json:"id"`
	Status   string                `json:"status"`
	Observed DiagnosticObservation `json:"observed"`
	Reason   string                `json:"reason"`
	Remedy   string                `json:"remedy"`
}

type DiagnosticObservation struct {
	State           string              `json:"state,omitempty"`
	InstanceID      string              `json:"instance_id,omitempty"`
	ProtocolVersion int                 `json:"protocol_version,omitempty"`
	RuntimeFeatures []string            `json:"runtime_features,omitempty"`
	Authentication  []DiagnosticAuth    `json:"authentication,omitempty"`
	Counts          *DiagnosticCounts   `json:"counts,omitempty"`
	Configured      *bool               `json:"configured,omitempty"`
	Executable      *bool               `json:"executable,omitempty"`
	Recovery        *DiagnosticRecovery `json:"recovery,omitempty"`
}

type DiagnosticRecovery struct {
	Held        int  `json:"held"`
	Released    int  `json:"released"`
	ServiceWide bool `json:"service_wide"`
}

type DiagnosticAuth struct {
	Provider       string                `json:"provider"`
	Mode           string                `json:"mode"`
	Configured     *bool                 `json:"configured,omitempty"`
	State          string                `json:"state"`
	ExpiresAt      *time.Time            `json:"expires_at,omitempty"`
	LastVerifiedAt *time.Time            `json:"last_verified_at,omitempty"`
	Route          string                `json:"route,omitempty"`
	ClaudeCode     *DiagnosticClaudeCode `json:"claude_code,omitempty"`
}

const DiagnosticClaudeCodeRoute = "claude_code"

type DiagnosticClaudeCode struct {
	Installed bool `json:"installed"`
	Enabled   bool `json:"enabled"`
	SignedIn  bool `json:"signed_in"`
}

type DiagnosticCounts struct {
	Total       int `json:"total"`
	Available   int `json:"available"`
	Unavailable int `json:"unavailable"`
}

func (s *Server) diagnostics(w http.ResponseWriter, r *http.Request, info RuntimeInfo) {
	query, queryErr := url.ParseQuery(r.URL.RawQuery)
	workspace := query.Get("workspace")
	if queryErr != nil || len(query["workspace"]) != 1 || !filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace ||
		!utf8.ValidString(workspace) || strings.ContainsRune(workspace, 0) || len(workspace) > 4096 {
		writeJSON(w, http.StatusBadRequest, struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}{"diagnostics requires one exact absolute workspace", "invalid_scope"})
		return
	}
	known := []string{"auth", "skills", "lsp", "browser"}
	selected := map[string]bool{}
	values, provided := query["features"]
	raw := "auth"
	if provided && len(values) == 1 {
		raw = values[0]
	}
	valid := !provided || len(values) == 1
	if len(raw) > 256 {
		valid = false
	}
	if raw != "" {
		for _, value := range strings.Split(raw, ",") {
			name := strings.TrimSpace(value)
			if !slices.Contains(known, name) || selected[name] {
				valid = false
			}
			selected[name] = true
		}
	}
	if !valid {
		writeJSON(w, http.StatusBadRequest, struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}{"diagnostic features must be unique supported names", "feature_unavailable"})
		return
	}
	report := DiagnosticReport{ObservedAt: time.Now().UTC(), Workspace: workspace, SelectedFeatures: []string{}}
	report.Checks = []DiagnosticCheck{
		{ID: "runtime.connection", Status: "ok", Reason: "serving",
			Observed: DiagnosticObservation{State: "serving", InstanceID: info.InstanceID}},
		{ID: "runtime.protocol", Status: "ok", Reason: "advertised_protocol",
			Observed: DiagnosticObservation{ProtocolVersion: info.Version, RuntimeFeatures: slices.Clone(info.Features)}},
		{ID: "runtime.configuration", Status: "not_checked", Reason: "core_unavailable",
			Remedy: "Select an available execution service."},
		{ID: "workspace", Status: "ok", Reason: "directory_present",
			Observed: DiagnosticObservation{State: "directory"}},
	}
	if s.Engine != nil {
		check := &report.Checks[2]
		check.Status, check.Reason, check.Remedy = "ok", "no_recovery_hold", ""
		check.Observed.State = "no_recovery_hold"
		holds := s.Engine.WorkspaceHolds(workspace)
		check.Observed.Recovery = &DiagnosticRecovery{Held: len(holds.Holds), Released: holds.Released, ServiceWide: holds.ServiceWide}
		if err := s.Engine.CheckExecutionWorkspace(workspace); err != nil {
			check.Status, check.Reason = "error", "workspace_execution_held"
			check.Observed.State = "held"
			check.Remedy = "Ask the service operator to inspect recovery; this observation does not repair or replay work."
		}
	}
	if entry, err := os.Stat(workspace); err != nil || !entry.IsDir() {
		check := &report.Checks[3]
		check.Status, check.Reason, check.Observed.State = "error", "workspace_unavailable", "unavailable"
		check.Remedy = "Select an existing accessible directory on the execution service's machine."
	}
	for _, name := range known {
		check := DiagnosticCheck{ID: name, Status: "not_checked", Reason: "not_selected",
			Remedy: "Select this feature to inspect its local readiness."}
		if selected[name] {
			report.SelectedFeatures = append(report.SelectedFeatures, name)
			switch name {
			case "auth":
				check = s.diagnosticAuth(r, report.ObservedAt)
			case "skills":
				check = s.diagnosticSkills(r)
			case "lsp":
				check = s.diagnosticLSP(workspace)
			case "browser":
				check = s.diagnosticBrowser()
			}
		}
		report.Checks = append(report.Checks, check)
		if r.Context().Err() != nil {
			return
		}
	}
	writeJSON(w, http.StatusOK, report)
}
