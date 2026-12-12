package server_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/browser"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/skills"
)

func TestDiagnosticsChecksOnlySelectedToolMetadata(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	workspace := canonicalTestWorkspace(t)
	reader := f.register(t, workspace, "read")
	f.engine.Skills.UserRoot = t.TempDir()
	for name, content := range map[string]string{
		"good": "private-skill-content-must-not-appear",
		"bad":  strings.Repeat("x", skills.MaxBytes+1),
	} {
		directory := filepath.Join(workspace, ".agents", "skills", name)
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.engine.Skills.DecideFolderSkills(t.Context(), workspace, skills.FolderAllowed); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(t.TempDir(), "private-browser-path")
	if err := os.WriteFile(executable, []byte("not an executable program; metadata only"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := f.engine.Browser.Configure(browser.Config{Executable: executable}); err != nil {
		t.Fatal(err)
	}
	raw := f.call(t, reader.Token, http.MethodGet,
		"/v1/diagnostics?workspace="+url.QueryEscape(workspace)+"&features=skills,lsp,browser", nil, http.StatusOK)
	var report server.DiagnosticReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	checks := map[string]server.DiagnosticCheck{}
	for _, check := range report.Checks {
		checks[check.ID] = check
	}
	counts := checks["skills"].Observed.Counts
	if checks["skills"].Status != "warning" || counts == nil || counts.Total != 2 || counts.Available != 1 || counts.Unavailable != 1 {
		t.Fatalf("skill inventory: %s", raw)
	}
	if checks["lsp"].Status != "not_checked" || checks["lsp"].Reason != "no_language_servers" ||
		checks["browser"].Status != "ok" || checks["browser"].Observed.Executable == nil || !*checks["browser"].Observed.Executable ||
		checks["auth"].Status != "not_checked" {
		t.Fatalf("selected tool states: %s", raw)
	}
	if strings.Contains(string(raw), "private-skill-content") || strings.Contains(string(raw), "private-browser-path") ||
		strings.Contains(string(raw), "SKILL.md") || len(f.engine.LSP.List()) != 0 {
		t.Fatalf("tool diagnostics exposed raw content or started a tool: %s", raw)
	}
}

func TestDiagnosticsReportsOnlyTheSelectedWorkspaceRecoveryHold(t *testing.T) {
	f, backend, held, available, _ := quarantineFixture(t, false)
	for _, workspace := range []string{held, available} {
		reader := f.register(t, workspace, "read")
		raw := f.call(t, reader.Token, http.MethodGet,
			"/v1/diagnostics?workspace="+url.QueryEscape(workspace)+"&features=", nil, http.StatusOK)
		var report server.DiagnosticReport
		if err := json.Unmarshal(raw, &report); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, check := range report.Checks {
			if check.ID == "runtime.configuration" {
				want := "ok"
				if workspace == held {
					want = "error"
				}
				if check.Status != want {
					t.Fatalf("workspace recovery hold: %s", raw)
				}
				found = true
			}
		}
		if !found || strings.Contains(string(raw), "damaged-run") || strings.Contains(string(raw), "damaged-process") ||
			strings.Contains(string(raw), "never-expose-this") || backend.calls.Load() != 0 {
			t.Fatalf("recovery diagnostics leaked identity or replayed work: %s", raw)
		}
	}
}
