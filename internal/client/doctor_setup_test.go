package client

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/protocol"
)

func TestDoctorSaysWhatSetupWroteAndWhatIsLeft(t *testing.T) {
	dir := t.TempDir()
	var routeOn, unread atomic.Bool
	var decision atomic.Value
	decision.Store(protocol.FolderSkillsUndecided)
	var mu sync.Mutex
	var asked []string
	socket := doctorUnixFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/capabilities":
			features := []string{}
			if routeOn.Load() {
				features = append(features, protocol.ClaudeCodeRouteFeature)
			}
			writeDoctorJSON(t, w, protocol.RuntimeInfo{Product: "biv-core", Version: 1, InstanceID: "fixture-instance", Features: features})
		case "/v1/skills/folders":
			mu.Lock()
			asked = append(asked, r.URL.Query().Get("workspace"))
			mu.Unlock()
			writeDoctorJSON(t, w, protocol.FolderSkills{Workspace: dir, Folder: dir, Decision: decision.Load().(string), Count: 2,
				Skills: []protocol.FolderSkillID{{ID: "review"}, {ID: "deploy"}}})
		default:
			report := doctorFixtureReport(dir, []string{"auth"})
			check := &report.Checks[4]
			check.Status, check.Reason = "ok", "stored_auth_metadata"
			for _, provider := range []string{"openai", "anthropic"} {
				for _, mode := range []string{"oauth", "api-key"} {
					configured := provider == "openai" && mode == "oauth"
					entry := protocol.DiagnosticAuth{Provider: provider, Mode: mode, Configured: &configured, State: "not_configured"}
					if configured && unread.Load() {
						entry.Configured, entry.State = nil, "not_checked"
					} else if configured {
						expires := report.ObservedAt.Add(time.Hour)
						entry.State, entry.ExpiresAt, entry.LastVerifiedAt = "refresh_verified", &expires, &report.ObservedAt
					}
					check.Observed.Authentication = append(check.Observed.Authentication, entry)
				}
			}
			writeDoctorJSON(t, w, report)
		}
	})
	exe := filepath.Join(dir, "biv-core")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	digest, err := activation.ExecutableDigest(exe)
	if err != nil {
		t.Fatal(err)
	}
	capability := filepath.Join(dir, "client.json")
	key, _ := json.Marshal(map[string]any{"version": 1, "socket": socket, "token": "fixture"})
	if err := os.WriteFile(capability, key, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "runtime.json")
	in := func(d time.Duration) *time.Time { at := time.Now().Add(d).UTC().Truncate(time.Second); return &at }
	register := func(expires *time.Time) {
		writeDoctorRegistration(t, path, activation.Registration{Version: 1, Executable: exe, SHA256: digest,
			Directory: filepath.Dir(socket), CapabilityFile: capability, ExpiresAt: expires})
	}
	doctor := func() protocol.DoctorReport {
		t.Helper()
		report, err := Doctor(t.Context(), DoctorConfig{Socket: filepath.Join(dir, "default.sock"), RegistrationPath: path, Workspace: dir}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	soon := in(3 * 24 * time.Hour)
	register(soon)
	report := doctor()
	if c := doctorCheck(t, report, "setup.connection"); c.Status != "warning" || c.Reason != "connection_ends_soon" ||
		!slices.Equal(c.Observed.Paths, []string{path, capability}) || c.Observed.ExpiresAt == nil || !c.Observed.ExpiresAt.Equal(*soon) {
		t.Fatalf("connection: %+v", c)
	}
	if c := doctorCheck(t, report, "setup.biv-core"); c.Status != "ok" || c.Reason != "pinned" || c.Observed.Path != exe {
		t.Fatalf("Biv Core: %+v", c)
	}
	if c := doctorCheck(t, report, "setup.chatgpt"); c.Status != "ok" || c.Reason != "signed_in" {
		t.Fatalf("ChatGPT: %+v", c)
	}
	if c := doctorCheck(t, report, "setup.claude_code"); c.Status != "ok" || c.Observed.State != "off" {
		t.Fatalf("Claude Code off: %+v", c)
	}
	mu.Lock()
	folders := slices.Clone(asked)
	mu.Unlock()
	if c := doctorCheck(t, report, "setup.folder_skills"); c.Status != "warning" || c.Reason != "folder_undecided" || c.Observed.Counts == nil ||
		*c.Observed.Counts != (protocol.DiagnosticCounts{Total: 2, Unavailable: 2}) || !slices.Equal(folders, []string{dir}) {
		t.Fatalf("folder skills: %+v, asked %v", c, folders)
	}
	decision.Store(protocol.FolderSkillsAllowed)
	if c := doctorCheck(t, doctor(), "setup.folder_skills"); c.Status != "ok" || c.Reason != "folder_allowed" ||
		*c.Observed.Counts != (protocol.DiagnosticCounts{Total: 2, Available: 2}) {
		t.Fatalf("an allowed folder: %+v", c)
	}
	routeOn.Store(true)
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	report = doctor()
	if c := doctorCheck(t, report, "setup.claude_code"); c.Status != "ok" || c.Reason != "route_on" || c.Observed.State != "on" {
		t.Fatalf("Claude Code on: %+v", c)
	}
	unread.Store(true)
	if c := doctorCheck(t, doctor(), "setup.chatgpt"); c.Status != "not_checked" || c.Reason != "auth_not_checked" {
		t.Fatalf("an unread sign-in: %+v", c)
	}
	unread.Store(false)
	if c := doctorCheck(t, report, "setup.biv-core"); c.Status != "warning" || c.Reason != "biv-core_changed" {
		t.Fatalf("a changed Biv Core: %+v", c)
	}
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	if c := doctorCheck(t, doctor(), "setup.biv-core"); c.Status != "error" || c.Reason != "biv-core_missing" {
		t.Fatalf("a missing Biv Core: %+v", c)
	}
	for _, tc := range []struct {
		expires        *time.Time
		status, reason string
	}{
		{nil, "ok", "registered_by_hand"},
		{in(-time.Hour), "error", "connection_ended"},
		{in(20 * 24 * time.Hour), "ok", "set_up"},
	} {
		register(tc.expires)
		if c := doctorCheck(t, doctor(), "setup.connection"); c.Status != tc.status || c.Reason != tc.reason {
			t.Errorf("expires %v: %+v", tc.expires, c)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if c := doctorCheck(t, doctor(), "setup.connection"); c.Status != "warning" || c.Reason != "not_set_up" ||
		!slices.Equal(c.Observed.Paths, []string{path}) {
		t.Fatalf("before setup: %+v", c)
	}
}

func TestDoctorSaysWhenTheInstalledBivCoreIsNotThePairedBuild(t *testing.T) {
	dir := t.TempDir()
	paired, other, link := filepath.Join(dir, "paired"), filepath.Join(dir, "other"), filepath.Join(dir, "biv-core")
	for file, body := range map[string]string{paired: "#!/bin/sh\necho paired\n", other: "#!/bin/sh\necho other\n"} {
		if err := os.WriteFile(file, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	digest, err := activation.ExecutableDigest(paired)
	if err != nil {
		t.Fatal(err)
	}
	registration := &activation.Registration{Version: 1, Executable: paired, SHA256: digest, CapabilityFile: filepath.Join(dir, "key")}
	engine := func(installed string) protocol.DiagnosticCheck {
		t.Helper()
		for _, c := range setupLocal(filepath.Join(dir, "runtime.json"), registration, time.Now(), installed) {
			if c.ID == "setup.biv-core" {
				return c
			}
		}
		t.Fatal("no setup.biv-core check")
		return protocol.DiagnosticCheck{}
	}
	if c := engine(other); c.Status != "warning" || c.Reason != "biv-core_unpaired" || !strings.Contains(c.Remedy, "biv setup --biv-core "+other) {
		t.Fatalf("an installed build that is not the paired one: %+v", c)
	}
	if err := os.Symlink(paired, link); err != nil {
		t.Fatal(err)
	}
	for _, installed := range []string{link, ""} {
		if c := engine(installed); c.Status != "ok" || c.Reason != "pinned" {
			t.Fatalf("installed %q is the paired build: %+v", installed, c)
		}
	}
}
