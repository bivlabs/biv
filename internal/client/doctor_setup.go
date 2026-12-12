package client

import (
	"context"
	"slices"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/protocol"
)

func setupLocal(path string, registration *activation.Registration, now time.Time, installed string) []protocol.DiagnosticCheck {
	if registration == nil {
		return []protocol.DiagnosticCheck{{ID: "setup.connection", Status: "warning", Reason: "not_set_up",
			Observed: protocol.DiagnosticObservation{State: "not_set_up", Paths: []string{path}}, Remedy: "Run biv setup."}}
	}
	paths := []string{path, registration.CapabilityFile}
	if registration.ManagementCapabilityFile != "" {
		paths = append(paths, registration.ManagementCapabilityFile)
	}
	connection := protocol.DiagnosticCheck{ID: "setup.connection", Status: "ok", Reason: "set_up",
		Observed: protocol.DiagnosticObservation{State: "set_up", Paths: paths, ExpiresAt: registration.ExpiresAt}}
	switch expires := registration.ExpiresAt; {
	case expires == nil:
		connection.Reason, connection.Observed.State = "registered_by_hand", "by_hand"
		connection.Remedy = "biv setup takes over its renewal."
	case !expires.After(now):
		connection.Status, connection.Reason, connection.Remedy = "error", "connection_ended", "Run biv setup."
	case expires.Sub(now) <= 7*24*time.Hour:
		connection.Status, connection.Reason = "warning", "connection_ends_soon"
		connection.Remedy = "The next biv start renews it; biv setup renews it now."
	}
	engine := protocol.DiagnosticCheck{ID: "setup.biv-core", Status: "ok", Reason: "pinned",
		Observed: protocol.DiagnosticObservation{State: "pinned", Path: registration.Executable,
			Version: activation.ExecutableVersion(registration.Executable)}}
	switch digest, err := activation.ExecutableDigest(registration.Executable); {
	case err != nil:
		engine.Status, engine.Reason, engine.Observed.State = "error", "biv-core_missing", "missing"
		engine.Remedy = "Run biv setup --biv-core PATH."
	case digest != registration.SHA256:
		engine.Status, engine.Reason, engine.Observed.State = "warning", "biv-core_changed", "changed"
		engine.Remedy = "The next biv start checks the new build and pins it."
	case installed != "":
		if other, err := activation.ExecutableDigest(installed); err == nil && other != registration.SHA256 {
			engine.Status, engine.Reason, engine.Observed.State = "warning", "biv-core_unpaired", "other_build_installed"
			engine.Remedy = "Run biv setup --biv-core " + installed + " --no-input to pair with the installed build."
		}
	}
	return []protocol.DiagnosticCheck{connection, engine}
}

func setupRemote(ctx context.Context, c *Client, workspace string, info protocol.RuntimeInfo, core protocol.DiagnosticReport) []protocol.DiagnosticCheck {
	chatgpt := protocol.DiagnosticCheck{ID: "setup.chatgpt", Status: "not_checked", Reason: "auth_not_checked",
		Remedy: "The engine did not report its sign-ins; see the auth check."}
	for _, check := range core.Checks {
		i := slices.IndexFunc(check.Observed.Authentication, func(a protocol.DiagnosticAuth) bool {
			return a.Provider == "openai" && a.Mode == "oauth" && a.Configured != nil
		})
		if i < 0 {
			continue
		}
		if *check.Observed.Authentication[i].Configured {
			chatgpt = protocol.DiagnosticCheck{ID: "setup.chatgpt", Status: "ok", Reason: "signed_in",
				Observed: protocol.DiagnosticObservation{State: "signed_in"}}
		} else {
			chatgpt = protocol.DiagnosticCheck{ID: "setup.chatgpt", Status: "warning", Reason: "not_signed_in",
				Observed: protocol.DiagnosticObservation{State: "not_signed_in"}, Remedy: "Run biv setup, or /login openai in biv."}
		}
		break
	}
	claude := protocol.DiagnosticCheck{ID: "setup.claude_code", Status: "ok", Reason: "route_off",
		Observed: protocol.DiagnosticObservation{State: "off"}, Remedy: "biv setup turns it on once Claude Code is installed."}
	if slices.Contains(info.Features, protocol.ClaudeCodeRouteFeature) {
		claude.Reason, claude.Observed.State = "route_on", "on"
		claude.Remedy = "biv auth claude-code status shows its sign-in."
	}
	folder := protocol.DiagnosticCheck{ID: "setup.folder_skills", Status: "warning", Reason: "folder_skills_unavailable",
		Remedy: "Run biv doctor again once the engine answers."}
	if status, err := c.FolderSkills(ctx, workspace); err == nil {
		available := 0
		if status.Decision == protocol.FolderSkillsAllowed || status.Decision == protocol.FolderSkillsUserRoot {
			available = status.Count
		}
		folder = protocol.DiagnosticCheck{ID: "setup.folder_skills", Status: "ok", Reason: "folder_" + status.Decision,
			Observed: protocol.DiagnosticObservation{State: status.Decision,
				Counts: &protocol.DiagnosticCounts{Total: status.Count, Available: available, Unavailable: status.Count - available}}}
		if status.Decision == protocol.FolderSkillsUndecided && status.Count > 0 {
			folder.Status, folder.Remedy = "warning", "Run biv-core skills folders allow "+workspace+" to use them, or biv-core skills folders decline "+workspace+" to leave them off."
		}
	}
	return []protocol.DiagnosticCheck{chatgpt, claude, folder}
}
