package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/protocol"
)

func Doctor(ctx context.Context, config DoctorConfig, features []string) (protocol.DoctorReport, error) {
	selected := []string{}
	if features == nil {
		selected = []string{"auth"}
	} else if len(features) > 0 {
		for _, feature := range features {
			if !slices.Contains([]string{"auth", "skills", "lsp", "browser"}, feature) {
				return protocol.DoctorReport{}, errors.New("diagnostic features must be unique supported names: auth, skills, lsp, browser")
			}
		}
		var err error
		selected, err = protocol.ParseDiagnosticFeatures(strings.Join(features, ","))
		if err != nil {
			return protocol.DoctorReport{}, err
		}
	}
	report := protocol.DoctorReport{
		ObservedAt: time.Now().UTC(), Workspace: config.Workspace,
		ClientVersion: protocol.ClientVersion(), SelectedFeatures: selected,
		Checks: []protocol.DiagnosticCheck{{
			ID: "client.build", Status: "ok", Reason: "build_identified",
			Observed: protocol.DiagnosticObservation{State: "identified"},
		}},
	}
	appendCheck := func(id, status, state, reason, remedy string) {
		report.Checks = append(report.Checks, protocol.DiagnosticCheck{
			ID: id, Status: status, Observed: protocol.DiagnosticObservation{State: state}, Reason: reason, Remedy: remedy,
		})
	}
	unavailable := func(reason, remedy string) (protocol.DoctorReport, error) {
		for _, id := range []string{"runtime.connection", "runtime.protocol", "runtime.configuration", "workspace", "auth", "skills", "lsp", "browser"} {
			appendCheck(id, "not_checked", "", reason, remedy)
		}
		return report, nil
	}

	workspaceValid := diagnosticPath(config.Workspace)
	switch {
	case !workspaceValid:
		appendCheck("client.workspace", "error", "invalid", "invalid_workspace",
			"Select one exact absolute workspace path.")
		report.Workspace = ""
	case config.RemoteWorkspace:
		appendCheck("client.workspace", "not_checked", "", "remote_workspace",
			"Workspace existence is checked only on the selected execution service's machine.")
	default:
		if info, err := os.Stat(config.Workspace); err != nil || !info.IsDir() {
			appendCheck("client.workspace", "error", "unavailable", "workspace_unavailable",
				"Select an existing accessible local workspace directory.")
		} else {
			appendCheck("client.workspace", "ok", "directory", "directory_present", "")
		}
	}

	socket, capability := config.Socket, config.CapabilityFile
	source, configured := "default", false
	var registration *activation.Registration
	if config.ExplicitSocket {
		source = "explicit"
	} else if config.RegistrationPath != "" {
		var err error
		registration, err = activation.ReadRegistration(config.RegistrationPath)
		if err != nil {
			appendCheck("client.configuration", "error", "invalid", "registration_unavailable",
				"Inspect the selected public runtime registration; doctor does not modify it.")
			appendCheck("client.connection", "not_checked", "", "configuration_unavailable",
				"Correct the selected public configuration before probing its endpoint.")
			return unavailable("configuration_unavailable", "Correct the selected public configuration and run doctor again.")
		}
		if registration != nil {
			socket, capability = filepath.Join(registration.Directory, "core.sock"), registration.CapabilityFile
			source, configured = "registration", true
		}
	}
	report.Checks = append(report.Checks, protocol.DiagnosticCheck{
		ID: "client.configuration", Status: "ok", Reason: "public_configuration_selected",
		Observed: protocol.DiagnosticObservation{State: source, Configured: &configured},
		Remedy:   "Configuration selection does not validate the helper executable or authorize preparation.",
	})
	if !config.ExplicitSocket && config.RegistrationPath != "" {
		report.Checks = append(report.Checks, setupLocal(config.RegistrationPath, registration, report.ObservedAt, config.BivCore)...)
	}
	if !diagnosticPath(socket) || config.BoundSocket != "" && config.BoundSocket != socket {
		appendCheck("client.connection", "error", "invalid", "endpoint_selection_mismatch",
			"Select the intended Unix endpoint again; the registered endpoint must match the open client's connection.")
		return unavailable("configuration_unavailable", "Resolve the endpoint selection before inspecting the core.")
	}
	if !workspaceValid {
		appendCheck("client.connection", "not_checked", "", "invalid_workspace",
			"Select one exact absolute workspace path before probing its endpoint.")
		return unavailable("invalid_workspace", "Select one exact absolute workspace path.")
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c := New(socket)
	var info protocol.RuntimeInfo
	status, err := doctorGet(ctx, c, "/v1/capabilities", &info)
	if err != nil || status != http.StatusOK {
		state, reason, remedy := "warning", "core_unavailable", "Make the selected core available explicitly, then run doctor again; doctor never starts it."
		switch status {
		case http.StatusUnauthorized, http.StatusForbidden:
			reason, remedy = "public_probe_denied", "Ask the service operator to expose the public capabilities probe on the selected endpoint."
		case http.StatusOK:
			state, reason, remedy = "error", "invalid_core_response", "Ask the service operator to inspect the selected core's public protocol response."
		}
		appendCheck("client.connection", state, "unavailable", reason, remedy)
		return unavailable(reason, remedy)
	}
	appendCheck("client.connection", "ok", "reachable", "public_probe_reached", "")
	if info.Product != "biv-core" || info.Version != 1 {
		appendCheck("client.protocol", "warning", "unsupported", "diagnostics_unsupported",
			"Select the Biv Core v1 service of this release.")
		return unavailable("diagnostics_unsupported", "Select a compatible execution service to inspect core diagnostics.")
	}
	appendCheck("client.protocol", "ok", "compatible", "diagnostics_supported", "")
	if capability != "" {
		token, err := activation.ReadCapability(capability, socket)
		if err != nil {
			appendCheck("client.capability", "error", "unavailable", "capability_unavailable",
				"Have the operator deliver an ordinary client capability for this exact socket and workspace.")
			return unavailable("capability_unavailable", "Supply the selected ordinary client capability; doctor never uses management authority.")
		}
		c.capability = func(context.Context) (string, error) { return token, nil }
		appendCheck("client.capability", "ok", "delivered", "capability_delivered",
			"The core still checks the delivered capability's workspace and read grants.")
	} else {
		appendCheck("client.capability", "not_checked", "", "capability_not_configured",
			"If required, have the operator deliver an ordinary client capability for this exact socket and workspace.")
	}
	query := url.Values{"workspace": {config.Workspace}, "features": {strings.Join(selected, ",")}}
	var core protocol.DiagnosticReport
	status, err = doctorGet(ctx, c, "/v1/diagnostics?"+query.Encode(), &core)
	if err != nil || status != http.StatusOK {
		state, reason, remedy := "warning", "core_unavailable", "Make the selected core available explicitly, then run doctor again."
		switch status {
		case http.StatusUnauthorized, http.StatusForbidden:
			state, reason, remedy = "error", "diagnostics_unauthorized", "Have the operator deliver an ordinary capability with read permission for this exact workspace; auth additionally needs auth.read."
		case http.StatusBadRequest:
			state, reason, remedy = "error", "diagnostics_scope_rejected", "Check the exact core-machine workspace and supported feature selection."
		case http.StatusNotFound:
			reason, remedy = "diagnostics_unsupported", "Select a compatible execution service implementing runtime.diagnostics.v1."
		case http.StatusOK:
			state, reason, remedy = "error", "invalid_diagnostic_report", "Ask the service operator to inspect the diagnostics protocol response."
		}
		appendCheck("client.diagnostics", state, "", reason, remedy)
		return unavailable(reason, remedy)
	}
	if !validateDiagnosticReport(&core, config.Workspace, selected, info) {
		appendCheck("client.diagnostics", "error", "", "invalid_diagnostic_report",
			"Ask the service operator to inspect the diagnostics response scope and required check shape.")
		return unavailable("invalid_diagnostic_report", "Obtain a valid scoped diagnostic report from the selected core.")
	}
	report.CoreObservedAt = &core.ObservedAt
	report.Checks = append(report.Checks, core.Checks...)
	if !config.ExplicitSocket {
		report.Checks = append(report.Checks, setupRemote(ctx, c, config.Workspace, info, core)...)
	}
	return report, nil
}

func diagnosticPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && utf8.ValidString(path) && len(path) <= 4096 &&
		strings.IndexFunc(path, func(r rune) bool { return r < 32 || r == 127 }) < 0
}

func doctorGet(ctx context.Context, c *Client, path string, target any) (status int, err error) {
	response, err := c.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, response.Body.Close()) }()
	if response.StatusCode != http.StatusOK {
		return response.StatusCode, nil
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (256<<10)+1))
	if err != nil || len(data) > 256<<10 {
		return response.StatusCode, protocol.ErrProtocol
	}
	if err := json.Unmarshal(data, target); err != nil {
		return response.StatusCode, protocol.ErrProtocol
	}
	return response.StatusCode, nil
}
