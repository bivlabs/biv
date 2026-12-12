package protocol

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

const DiagnosticsFeature = "runtime.diagnostics.v1"

type DiagnosticReport struct {
	ObservedAt       time.Time         `json:"observed_at"`
	Workspace        string            `json:"workspace"`
	SelectedFeatures []string          `json:"selected_features"`
	Checks           []DiagnosticCheck `json:"checks"`
}

type DoctorReport struct {
	ObservedAt       time.Time         `json:"observed_at"`
	CoreObservedAt   *time.Time        `json:"core_observed_at,omitempty"`
	Workspace        string            `json:"workspace"`
	ClientVersion    string            `json:"client_version"`
	SelectedFeatures []string          `json:"selected_features"`
	Checks           []DiagnosticCheck `json:"checks"`
}

func (report DoctorReport) MarshalJSON() ([]byte, error) {
	type safeReport DoctorReport
	return json.Marshal(safeReport(report))
}

type DiagnosticCheck struct {
	ID       string                `json:"id"`
	Status   string                `json:"status"`
	Observed DiagnosticObservation `json:"observed"`
	Reason   string                `json:"reason"`
	Remedy   string                `json:"remedy"`
}

type DiagnosticObservation struct {
	State           string            `json:"state,omitempty"`
	InstanceID      string            `json:"instance_id,omitempty"`
	ProtocolVersion int               `json:"protocol_version,omitempty"`
	RuntimeFeatures []string          `json:"runtime_features,omitempty"`
	Authentication  []DiagnosticAuth  `json:"authentication,omitempty"`
	Counts          *DiagnosticCounts `json:"counts,omitempty"`
	Configured      *bool             `json:"configured,omitempty"`
	Executable      *bool             `json:"executable,omitempty"`
	Paths           []string          `json:"paths,omitempty"`
	Path            string            `json:"path,omitempty"`
	Version         string            `json:"version,omitempty"`
	ExpiresAt       *time.Time        `json:"expires_at,omitempty"`
}

type DiagnosticAuth struct {
	Provider       string     `json:"provider"`
	Mode           string     `json:"mode"`
	Configured     *bool      `json:"configured,omitempty"`
	State          string     `json:"state"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	LastVerifiedAt *time.Time `json:"last_verified_at,omitempty"`
}

type DiagnosticCounts struct {
	Total       int `json:"total"`
	Available   int `json:"available"`
	Unavailable int `json:"unavailable"`
}

func ParseDiagnosticFeatures(value string) ([]string, error) {
	known := []string{"auth", "skills", "lsp", "browser"}
	switch strings.TrimSpace(value) {
	case "", "auth":
		return []string{"auth"}, nil
	case "none":
		return []string{}, nil
	case "all":
		return known, nil
	}
	selected := make(map[string]bool)
	if len(value) > 256 {
		return nil, errors.New("diagnostic features must be auth, skills, lsp, browser, all, or none")
	}
	for entry := range strings.SplitSeq(value, ",") {
		name := strings.TrimSpace(entry)
		if !slices.Contains(known, name) || selected[name] {
			return nil, errors.New("diagnostic features must be unique supported names: auth, skills, lsp, browser")
		}
		selected[name] = true
	}
	result := []string{}
	for _, name := range known {
		if selected[name] {
			result = append(result, name)
		}
	}
	return result, nil
}
