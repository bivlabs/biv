package client

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/protocol"
)

func doctorUnixFixture(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	directory, err := os.MkdirTemp("", "doctor-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	socket := filepath.Join(directory, "core.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("doctor made a non-read request: %s %s", r.Method, r.URL.Path)
		}
		handler(w, r)
	}), ReadHeaderTimeout: time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		select {
		case err := <-done:
			if !errors.Is(err, http.ErrServerClosed) {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("doctor fixture did not stop")
		}
	})
	return socket
}

func doctorFixtureReport(workspace string, features []string) protocol.DiagnosticReport {
	report := protocol.DiagnosticReport{
		ObservedAt: time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC), Workspace: workspace,
		SelectedFeatures: append([]string{}, features...),
		Checks: []protocol.DiagnosticCheck{
			{ID: "runtime.connection", Status: "ok", Reason: "serving", Observed: protocol.DiagnosticObservation{State: "serving", InstanceID: "fixture-instance"}},
			{ID: "runtime.protocol", Status: "ok", Reason: "advertised_protocol", Observed: protocol.DiagnosticObservation{ProtocolVersion: 1, RuntimeFeatures: []string{protocol.DiagnosticsFeature}}},
			{ID: "runtime.configuration", Status: "ok", Reason: "no_recovery_hold", Observed: protocol.DiagnosticObservation{State: "no_recovery_hold"}},
			{ID: "workspace", Status: "ok", Reason: "directory_present", Observed: protocol.DiagnosticObservation{State: "directory"}},
		},
	}
	for _, feature := range []string{"auth", "skills", "lsp", "browser"} {
		check := protocol.DiagnosticCheck{ID: feature, Status: "not_checked", Reason: "not_selected"}
		if slices.Contains(features, feature) {
			switch feature {
			case "auth":
				check.Reason = "auth_permission_required"
			case "skills":
				check.Status, check.Reason = "ok", "skill_catalog_read"
				check.Observed.Counts = &protocol.DiagnosticCounts{Total: 2, Available: 2}
			case "lsp":
				check.Reason = "no_language_servers"
				check.Observed.Counts = &protocol.DiagnosticCounts{}
			case "browser":
				check.Reason = "browser_unavailable"
			}
		}
		report.Checks = append(report.Checks, check)
	}
	return report
}

func writeDoctorJSON(t *testing.T, w io.Writer, value any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Error(err)
	}
}

func doctorCapabilities(t *testing.T, w io.Writer) {
	t.Helper()
	writeDoctorJSON(t, w, protocol.RuntimeInfo{Product: "biv-core", Version: 1, InstanceID: "fixture-instance", Features: []string{protocol.DiagnosticsFeature}})
}

func doctorCheck(t *testing.T, report protocol.DoctorReport, id string) protocol.DiagnosticCheck {
	t.Helper()
	for _, check := range report.Checks {
		if check.ID == id {
			return check
		}
	}
	t.Fatalf("missing %s check: %+v", id, report)
	return protocol.DiagnosticCheck{}
}

func doctorCoreNotChecked(t *testing.T, report protocol.DoctorReport) {
	t.Helper()
	if report.CoreObservedAt != nil {
		t.Fatal("unavailable core acquired an observation timestamp")
	}
	for _, id := range []string{"runtime.connection", "runtime.protocol", "runtime.configuration", "workspace", "auth", "skills", "lsp", "browser"} {
		if check := doctorCheck(t, report, id); check.Status != "not_checked" {
			t.Fatalf("unobserved core check became %s: %+v", check.Status, check)
		}
	}
}

func writeDoctorRegistration(t *testing.T, path string, registration activation.Registration) {
	t.Helper()
	data, err := json.Marshal(registration)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorAbsentRegisteredCoreNeverPreparesOrTouchesFiles(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "helper-launched")
	helper := filepath.Join(dir, "helper")
	script := []byte("#!/bin/sh\nprintf launched > '" + marker + "'\nexit 99\n")
	if err := os.WriteFile(helper, script, 0700); err != nil {
		t.Fatal(err)
	}
	registration := activation.Registration{
		Version: 1, Executable: helper, SHA256: fmt.Sprintf("%x", sha256.Sum256(script)),
		Directory: filepath.Join(dir, "uncreated-core"), CapabilityFile: filepath.Join(dir, "ordinary"),
		ManagementCapabilityFile: filepath.Join(dir, "management"),
	}
	for _, file := range []string{registration.CapabilityFile, registration.ManagementCapabilityFile} {
		if err := os.WriteFile(file, []byte("private-invalid-fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "registration.json")
	writeDoctorRegistration(t, path, registration)
	before := map[string][]byte{}
	for _, file := range []string{helper, path, registration.CapabilityFile, registration.ManagementCapabilityFile} {
		var err error
		before[file], err = os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
	}
	report, err := Doctor(t.Context(), DoctorConfig{Socket: filepath.Join(dir, "default.sock"), RegistrationPath: path, Workspace: dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	doctorCoreNotChecked(t, report)
	if doctorCheck(t, report, "client.workspace").Status != "ok" || doctorCheck(t, report, "client.connection").Status != "warning" {
		t.Fatalf("core absence destroyed local checks: %+v", report)
	}
	for _, absent := range []string{marker, registration.Directory} {
		if _, err := os.Stat(absent); !os.IsNotExist(err) {
			t.Fatalf("doctor prepared or launched helper: %s: %v", absent, err)
		}
	}
	for file, original := range before {
		got, err := os.ReadFile(file)
		if err != nil || string(got) != string(original) {
			t.Fatalf("doctor changed %s: %v", file, err)
		}
	}
	for _, check := range report.Checks {
		if check.ID == "client.capability" {
			t.Fatal("doctor inspected capability before a reachable compatible public probe")
		}
	}
}

func TestDoctorCapabilityIsReadOnlyAfterCompatiblePublicProbe(t *testing.T) {
	dir := t.TempDir()
	capability := filepath.Join(dir, "ordinary.json")
	features := []string{"auth", "skills", "lsp", "browser"}
	var calls atomic.Int32
	socket := doctorUnixFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/v1/capabilities":
			if r.Header.Get("Authorization") != "" {
				t.Error("public probe sent authority")
			}
			data, _ := json.Marshal(map[string]any{"version": 1, "socket": r.Context().Value(http.LocalAddrContextKey).(net.Addr).String(), "token": "ordinary-fixture"})
			if err := os.WriteFile(capability, data, 0600); err != nil {
				t.Error(err)
			}
			doctorCapabilities(t, w)
		case "/v1/diagnostics":
			if r.Header.Get("Authorization") != "Bearer ordinary-fixture" || r.URL.Query().Get("workspace") != dir ||
				r.URL.Query().Get("features") != "auth,skills,lsp,browser" || len(r.URL.Query()["features"]) != 1 {
				t.Errorf("wrong scoped diagnostic request: %s", r.URL)
			}
			report := doctorFixtureReport(dir, features)
			report.Checks[6].Remedy = "private-token https://auth.invalid/?code=secret"
			writeDoctorJSON(t, w, report)
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
		}
	})
	report, err := Doctor(t.Context(), DoctorConfig{Socket: socket, ExplicitSocket: true, CapabilityFile: capability, Workspace: dir}, []string{"browser", "lsp", "skills", "auth"})
	if err != nil || calls.Load() != 2 || report.CoreObservedAt == nil {
		t.Fatalf("authorized scoped report failed: calls=%d report=%+v err=%v", calls.Load(), report, err)
	}
	if !slices.Equal(report.SelectedFeatures, features) || doctorCheck(t, report, "auth").Status != "not_checked" ||
		doctorCheck(t, report, "skills").Observed.Counts.Available != 2 {
		t.Fatalf("feature evidence changed: %+v", report)
	}
	data, err := report.MarshalJSON()
	if err != nil || strings.Contains(string(data), "private-token") || strings.Contains(string(data), "https://auth") ||
		strings.Contains(string(data), "ordinary-fixture") {
		t.Fatalf("diagnostic output disclosed untrusted data: %s %v", data, err)
	}
}

func TestDoctorPublicGateNeverAdvancesToCapabilityOrDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"absent", `{"error":"private-token"}`, 404},
		{"denied", `{"error":"https://auth.invalid/?token=secret"}`, 401},
		{"incompatible", `{"product":"biv-core","version":2,"features":["runtime.diagnostics.v1"]}`, 200},
		{"wrong_product", `{"product":"other","version":1,"features":["runtime.diagnostics.v1"]}`, 200},
		{"malformed", `{"private-token":`, 200},
		{"redirect", `private-token`, 302},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			socket := doctorUnixFixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/v1/capabilities" || r.Header.Get("Authorization") != "" {
					t.Error("public gate performed a private request")
				}
				w.Header().Set("Location", "https://auth.invalid/private-token")
				w.WriteHeader(tc.status)
				if _, err := io.WriteString(w, tc.body); err != nil {
					t.Error(err)
				}
			})
			report, err := Doctor(t.Context(), DoctorConfig{Socket: socket, ExplicitSocket: true, Workspace: t.TempDir(),
				CapabilityFile: "/unreadable-private-fixture"}, nil)
			if err != nil || calls.Load() != 1 {
				t.Fatalf("public gate failed: %v calls=%d", err, calls.Load())
			}
			doctorCoreNotChecked(t, report)
			if tc.name == "malformed" && doctorCheck(t, report, "client.connection").Status != "error" {
				t.Fatal("malformed public response was not reported as an error")
			}
			for _, check := range report.Checks {
				if check.ID == "client.capability" {
					t.Fatal("public gate advanced to capability inspection")
				}
			}
			data, _ := report.MarshalJSON()
			if strings.Contains(string(data), "private-token") || strings.Contains(string(data), "https://") {
				t.Fatalf("raw public error escaped: %s", data)
			}
		})
	}
}

func TestDoctorRejectsUntrustedScopedReportsAndErrors(t *testing.T) {
	for _, mutation := range []string{"workspace", "status", "missing", "duplicate", "feature_scope", "instance", "protocol", "reason", "state", "counts", "null_features", "unknown_auth_route", "secret_error", "forbidden", "invalid_scope", "oversize", "trailing"} {
		t.Run(mutation, func(t *testing.T) {
			dir := t.TempDir()
			features := []string{"skills"}
			socket := doctorUnixFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/capabilities" {
					doctorCapabilities(t, w)
					return
				}
				core := doctorFixtureReport(dir, features)
				switch mutation {
				case "workspace":
					core.Workspace = "/other-workspace"
				case "status":
					core.Checks[0].Status = "private-token"
				case "missing":
					core.Checks = core.Checks[:7]
				case "duplicate":
					core.Checks[7] = core.Checks[6]
				case "feature_scope":
					core.SelectedFeatures = []string{"auth"}
				case "instance":
					core.Checks[0].Observed.InstanceID = "different-instance"
				case "protocol":
					core.Checks[1].Observed.ProtocolVersion = 2
				case "reason":
					core.Checks[0].Reason = "private-token"
				case "state":
					core.Checks[3].Observed.State = "https://auth.invalid"
				case "counts":
					core.Checks[5].Observed.Counts.Available = -1
				case "null_features":
					core.SelectedFeatures = nil
				case "unknown_auth_route":
					core.SelectedFeatures = []string{"auth"}
					core.Checks[4].Status, core.Checks[4].Reason = "ok", "stored_auth_metadata"
					core.Checks[4].Observed.Authentication = []protocol.DiagnosticAuth{{Provider: "private-token"}}
				case "secret_error", "forbidden", "invalid_scope":
					code := map[string]int{"secret_error": 401, "forbidden": 403, "invalid_scope": 400}[mutation]
					w.WriteHeader(code)
					_, _ = io.WriteString(w, `{"error":"private-token https://auth.invalid","code":"private-token"}`)
					return
				case "oversize":
					_, _ = io.WriteString(w, strings.Repeat(" ", 256<<10)+"{}")
					return
				case "trailing":
					writeDoctorJSON(t, w, core)
					_, _ = io.WriteString(w, `{}`)
					return
				}
				writeDoctorJSON(t, w, core)
			})
			report, err := Doctor(t.Context(), DoctorConfig{Socket: socket, ExplicitSocket: true, Workspace: dir}, features)
			if err != nil {
				t.Fatal(err)
			}
			doctorCoreNotChecked(t, report)
			if doctorCheck(t, report, "client.diagnostics").Status != "error" {
				t.Fatalf("malformed/unauthorized diagnostic report accepted: %+v", report)
			}
			data, _ := report.MarshalJSON()
			if strings.Contains(string(data), "private-token") || strings.Contains(string(data), "https://auth") {
				t.Fatalf("untrusted report escaped validation: %s", data)
			}
		})
	}
}

func TestDoctorRegistrationSelectionAndNoManagementFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registration.json")
	var calls atomic.Int32
	socket := doctorUnixFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/capabilities" {
			t.Error("invalid ordinary delivery fell back to management")
		}
		doctorCapabilities(t, w)
	})
	registration := activation.Registration{Version: 1, Executable: filepath.Join(dir, "helper"), SHA256: strings.Repeat("0", 64),
		Directory: filepath.Dir(socket), CapabilityFile: filepath.Join(dir, "ordinary"), ManagementCapabilityFile: filepath.Join(dir, "management")}
	data, _ := json.Marshal(map[string]any{"version": 1, "socket": socket, "token": "management-fixture"})
	if err := os.WriteFile(registration.ManagementCapabilityFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	writeDoctorRegistration(t, path, registration)
	report, err := Doctor(t.Context(), DoctorConfig{Socket: filepath.Join(dir, "default.sock"), RegistrationPath: path, Workspace: dir}, nil)
	if err != nil || calls.Load() != 1 || doctorCheck(t, report, "client.capability").Reason != "capability_unavailable" {
		t.Fatalf("ordinary delivery failure was hidden: %+v %v calls=%d", report, err, calls.Load())
	}
	doctorCoreNotChecked(t, report)

	report, err = Doctor(t.Context(), DoctorConfig{Socket: filepath.Join(dir, "default.sock"), RegistrationPath: path,
		Workspace: dir, BoundSocket: filepath.Join(dir, "open-client.sock")}, nil)
	if err != nil || calls.Load() != 1 || doctorCheck(t, report, "client.connection").Reason != "endpoint_selection_mismatch" {
		t.Fatalf("registration reread switched the TUI endpoint: %+v %v", report, err)
	}
	doctorCoreNotChecked(t, report)

	if err := os.WriteFile(path, []byte(`{"secret":"private-registration"}`), 0600); err != nil {
		t.Fatal(err)
	}
	report, err = Doctor(t.Context(), DoctorConfig{Socket: filepath.Join(dir, "absent.sock"), RegistrationPath: path,
		Workspace: dir, ExplicitSocket: true}, nil)
	if err != nil || doctorCheck(t, report, "client.configuration").Observed.State != "explicit" {
		t.Fatalf("explicit socket read unrelated registration: %+v %v", report, err)
	}
}

func TestDoctorLocalRemoteWorkspaceAndFeatureDefaults(t *testing.T) {
	dir := t.TempDir()
	for _, remote := range []bool{false, true} {
		for _, features := range [][]string{nil, {}} {
			report, err := Doctor(t.Context(), DoctorConfig{Socket: filepath.Join(dir, "absent.sock"), ExplicitSocket: true,
				Workspace: filepath.Join(dir, "missing-workspace"), RemoteWorkspace: remote}, features)
			if err != nil {
				t.Fatal(err)
			}
			want := "error"
			if remote {
				want = "not_checked"
			}
			if check := doctorCheck(t, report, "client.workspace"); check.Status != want {
				t.Fatalf("remote=%t: %+v", remote, check)
			}
			if report.SelectedFeatures == nil || (features == nil && !slices.Equal(report.SelectedFeatures, []string{"auth"})) ||
				(features != nil && len(report.SelectedFeatures) != 0) {
				t.Fatalf("feature defaults changed: input=%v report=%v", features, report.SelectedFeatures)
			}
		}
	}
	for _, features := range [][]string{{"all"}, {"auth", "auth"}, {"secret-token"}, {"skills,lsp"}} {
		_, err := Doctor(t.Context(), DoctorConfig{}, features)
		if err == nil || strings.Contains(err.Error(), "secret-token") {
			t.Fatalf("invalid feature slice accepted or exposed: %v", err)
		}
	}
}

func TestDoctorCancellationRetainsLocalReport(t *testing.T) {
	entered := make(chan struct{})
	socket := doctorUnixFixture(t, func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan protocol.DoctorReport, 1)
	go func() {
		report, _ := Doctor(ctx, DoctorConfig{Socket: socket, ExplicitSocket: true, Workspace: t.TempDir()}, nil)
		done <- report
	}()
	select {
	case <-entered:
		cancel()
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("doctor did not reach public probe")
	}
	select {
	case report := <-done:
		doctorCoreNotChecked(t, report)
		doctorCheck(t, report, "client.build")
	case <-time.After(5 * time.Second):
		t.Fatal("doctor did not observe cancellation")
	}
}

func TestDoctorFullTypedAuthenticationAndToolObservations(t *testing.T) {
	for _, tc := range []struct {
		status, reason, state string
	}{
		{"ok", "stored_auth_metadata", "refresh_verified"},
		{"warning", "auth_unverified", "unverified"},
		{"warning", "auth_refresh_not_attempted", "unverified"},
		{"error", "auth_action_required", "recovery_required"},
		{"error", "auth_metadata_unavailable", "not_checked"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			dir := t.TempDir()
			features := []string{"auth", "skills", "lsp", "browser"}
			socket := doctorUnixFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/capabilities" {
					doctorCapabilities(t, w)
					return
				}
				report := doctorFixtureReport(dir, features)
				check := &report.Checks[4]
				check.Status, check.Reason = tc.status, tc.reason
				for _, provider := range []string{"openai", "anthropic"} {
					for _, mode := range []string{"oauth", "api-key"} {
						configured := provider == "openai" && mode == "oauth"
						entry := protocol.DiagnosticAuth{Provider: provider, Mode: mode, Configured: &configured, State: "not_configured"}
						if configured {
							entry.State = tc.state
							if tc.state == "not_checked" {
								entry.Configured = nil
							} else {
								expires := report.ObservedAt.Add(time.Hour)
								entry.ExpiresAt = &expires
								if tc.state == "refresh_verified" {
									entry.LastVerifiedAt = &report.ObservedAt
								}
							}
						}
						check.Observed.Authentication = append(check.Observed.Authentication, entry)
					}
				}
				report.Checks[6].Status, report.Checks[6].Reason = "warning", "language_servers_not_running"
				report.Checks[6].Observed.Counts = &protocol.DiagnosticCounts{Total: 2, Available: 1, Unavailable: 1}
				report.Checks[7].Status, report.Checks[7].Reason = "ok", "browser_executable_present"
				present := true
				report.Checks[7].Observed.Configured, report.Checks[7].Observed.Executable = &present, &present
				report.Checks[7].Observed.State = "private-token"
				data, err := json.Marshal(report)
				if err != nil {
					t.Error(err)
				}
				var raw map[string]any
				if err := json.Unmarshal(data, &raw); err != nil {
					t.Error(err)
				}
				raw["token"] = "private-token"
				checks := raw["checks"].([]any)
				checks[4].(map[string]any)["observed"].(map[string]any)["account_id"] = "private-token"
				writeDoctorJSON(t, w, raw)
			})
			report, err := Doctor(t.Context(), DoctorConfig{Socket: socket, ExplicitSocket: true, Workspace: dir}, features)
			if err != nil || report.CoreObservedAt == nil {
				t.Fatalf("T10 observation rejected: %+v %v", report, err)
			}
			auth := doctorCheck(t, report, "auth")
			if auth.Status != tc.status || len(auth.Observed.Authentication) != 4 ||
				auth.Observed.Authentication[0].State != tc.state ||
				(tc.state == "not_checked") != (auth.Observed.Authentication[0].Configured == nil) {
				t.Fatalf("authentication evidence changed: %+v", auth)
			}
			data, _ := report.MarshalJSON()
			if strings.Contains(string(data), "private-token") {
				t.Fatalf("unknown diagnostic fields survived: %s", data)
			}
		})
	}
}

func TestDoctorInvalidRegistrationAndCapabilityScopeAreSafe(t *testing.T) {
	dir := t.TempDir()
	registration := filepath.Join(dir, "runtime.json")
	if err := os.WriteFile(registration, []byte(`{"invalid":"private-token"}`), 0600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	socket := doctorUnixFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/capabilities" {
			t.Error("wrong-socket capability reached diagnostics")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		doctorCapabilities(t, w)
	})
	report, err := Doctor(t.Context(), DoctorConfig{Socket: socket, RegistrationPath: registration, Workspace: dir}, nil)
	if err != nil || calls.Load() != 0 || doctorCheck(t, report, "client.configuration").Status != "error" ||
		doctorCheck(t, report, "client.connection").Status != "not_checked" {
		t.Fatalf("invalid registration reached service: %+v %v", report, err)
	}
	capability := filepath.Join(dir, "ordinary.json")
	data, _ := json.Marshal(map[string]any{"version": 1, "socket": "/another/socket", "token": "private-token"})
	if err := os.WriteFile(capability, data, 0600); err != nil {
		t.Fatal(err)
	}
	report, err = Doctor(t.Context(), DoctorConfig{Socket: socket, ExplicitSocket: true, CapabilityFile: capability, Workspace: dir}, nil)
	if err != nil || calls.Load() != 1 || doctorCheck(t, report, "client.capability").Status != "error" {
		t.Fatalf("wrong-socket capability accepted: %+v %v", report, err)
	}
	doctorCoreNotChecked(t, report)
	output, _ := report.MarshalJSON()
	if strings.Contains(string(output), "private-token") {
		t.Fatalf("capability contents escaped: %s", output)
	}
}
