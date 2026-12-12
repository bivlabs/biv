package cli_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/cli"
	"github.com/bivlabs/biv/internal/protocol"
)

func cliDoctorCheck(t *testing.T, report protocol.DoctorReport, id string) protocol.DiagnosticCheck {
	t.Helper()
	for _, check := range report.Checks {
		if check.ID == id {
			return check
		}
	}
	t.Fatalf("missing %s check", id)
	return protocol.DiagnosticCheck{}
}

func TestDoctorCLIAbsentRegisteredCoreEmitsJSONWithoutPreparation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	path := filepath.Join(home, ".biv", "settings", "runtime.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	marker, helper := filepath.Join(home, "launched"), filepath.Join(home, "helper")
	script := []byte("#!/bin/sh\nprintf called > '" + marker + "'\nexit 1\n")
	if err := os.WriteFile(helper, script, 0700); err != nil {
		t.Fatal(err)
	}
	registration := activation.Registration{
		Version: 1, Executable: helper, SHA256: fmt.Sprintf("%x", sha256.Sum256(script)),
		Directory: filepath.Join(home, "uncreated-core"), CapabilityFile: filepath.Join(home, "ordinary"),
		ManagementCapabilityFile: filepath.Join(home, "management"),
	}
	for _, file := range []string{registration.CapabilityFile, registration.ManagementCapabilityFile} {
		if err := os.WriteFile(file, []byte("private-invalid-fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := json.Marshal(registration)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "biv-core"), []byte("#!/bin/sh\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var output bytes.Buffer
	err := cli.Run(bounded(t), []string{"doctor", "--json"}, cli.Streams{In: strings.NewReader(""), Out: &output, Err: io.Discard})
	if err != nil {
		t.Fatalf("missing core became total diagnostic failure: %v", err)
	}
	if !strings.Contains(output.String(), `"reason":"biv-core_unpaired"`) {
		t.Fatalf("doctor did not compare the installed Biv Core with the paired build: %s", output.String())
	}
	var report protocol.DoctorReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatalf("doctor stdout is not one JSON report: %s: %v", output.String(), err)
	}
	if report.ClientVersion == "" || report.ObservedAt.IsZero() || report.CoreObservedAt != nil ||
		!slices.Equal(report.SelectedFeatures, []string{"auth"}) || cliDoctorCheck(t, report, "client.workspace").Status != "ok" {
		t.Fatalf("local diagnostic report incomplete: %s", output.String())
	}
	for _, id := range []string{"runtime.connection", "runtime.protocol", "runtime.configuration", "workspace", "auth", "skills", "lsp", "browser"} {
		if cliDoctorCheck(t, report, id).Status != "not_checked" {
			t.Fatalf("%s fabricated an observation: %s", id, output.String())
		}
	}
	for _, absent := range []string{marker, registration.Directory} {
		if _, err := os.Stat(absent); !os.IsNotExist(err) {
			t.Fatalf("doctor prepared registered helper: %v", err)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, after) || strings.Contains(output.String(), "private-invalid") {
		t.Fatalf("registration changed or private file escaped: %v", err)
	}
}

func TestDoctorCLISharedFeatureExpansionAndGETScope(t *testing.T) {
	for _, tc := range []struct {
		name, value, wire string
		want              []string
	}{
		{"default", "", "auth", []string{"auth"}},
		{"all", "all", "auth,skills,lsp,browser", []string{"auth", "skills", "lsp", "browser"}},
		{"none", "none", "", []string{}},
		{"ordered", "lsp,skills", "skills,lsp", []string{"skills", "lsp"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := filepath.Join(t.TempDir(), "core-only")
			var calls atomic.Int32
			h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
					t.Errorf("doctor made a non-public/write request: %s", r.Method)
				}
				if r.URL.Path == "/v1/capabilities" {
					sendJSON(t, w, `{"product":"biv-core","version":1,"instance_id":"fixture","features":["runtime.diagnostics.v1"]}`)
					return
				}
				if r.URL.Path != "/v1/diagnostics" || len(r.URL.Query()["features"]) != 1 ||
					r.URL.Query().Get("features") != tc.wire || r.URL.Query().Get("workspace") != workspace {
					t.Errorf("doctor wire scope differs: %s", r.URL)
				}
				report := protocol.DiagnosticReport{ObservedAt: time.Now().UTC(), Workspace: workspace, SelectedFeatures: tc.want,
					Checks: []protocol.DiagnosticCheck{
						{ID: "runtime.connection", Status: "ok", Reason: "serving", Observed: protocol.DiagnosticObservation{State: "serving", InstanceID: "fixture"}},
						{ID: "runtime.protocol", Status: "ok", Reason: "advertised_protocol", Observed: protocol.DiagnosticObservation{ProtocolVersion: 1, RuntimeFeatures: []string{protocol.DiagnosticsFeature}}},
						{ID: "runtime.configuration", Status: "not_checked", Reason: "core_unavailable"},
						{ID: "workspace", Status: "ok", Reason: "directory_present", Observed: protocol.DiagnosticObservation{State: "directory"}},
					}}
				for _, feature := range []string{"auth", "skills", "lsp", "browser"} {
					reason := "not_selected"
					if slices.Contains(tc.want, feature) {
						reason = map[string]string{"auth": "auth_permission_required", "skills": "core_unavailable", "lsp": "lsp_unavailable", "browser": "browser_unavailable"}[feature]
					}
					report.Checks = append(report.Checks, protocol.DiagnosticCheck{ID: feature, Status: "not_checked", Reason: reason})
				}
				if err := json.NewEncoder(w).Encode(report); err != nil {
					t.Error(err)
				}
			})
			args := []string{"doctor", "--json", "--workspace", workspace}
			if tc.value != "" {
				args = append(args, "--features", tc.value)
			}
			output, err := h.run(bounded(t), args...)
			if err != nil || calls.Load() != 2 {
				t.Fatalf("doctor report: %s err=%v calls=%d", output, err, calls.Load())
			}
			var report protocol.DoctorReport
			if err := json.Unmarshal(output, &report); err != nil || report.CoreObservedAt == nil ||
				!slices.Equal(report.SelectedFeatures, tc.want) || report.SelectedFeatures == nil ||
				cliDoctorCheck(t, report, "client.workspace").Status != "not_checked" {
				t.Fatalf("doctor JSON scope/selection invalid: %s: %v", output, err)
			}
		})
	}
}

func TestDoctorCLIErrorChecksPreserveJSONAndSanitizeHTTPBodies(t *testing.T) {
	h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("doctor wrote %s", r.Method)
		}
		if r.URL.Path == "/v1/capabilities" {
			sendJSON(t, w, `{"product":"biv-core","version":1,"features":["runtime.diagnostics.v1"]}`)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		sendJSON(t, w, `{"error":"private-token https://auth.invalid","code":"private-value"}`)
	})
	output, err := h.run(bounded(t), "doctor", "--json")
	if err == nil || err.Error() != "doctor found error checks; see the diagnostic report" {
		t.Fatalf("doctor error exit policy changed: %v", err)
	}
	var report protocol.DoctorReport
	if decodeErr := json.Unmarshal(output, &report); decodeErr != nil ||
		cliDoctorCheck(t, report, "client.diagnostics").Status != "error" ||
		cliDoctorCheck(t, report, "runtime.connection").Status != "not_checked" {
		t.Fatalf("error destroyed complete JSON report: %s %v", output, decodeErr)
	}
	if strings.Contains(string(output)+err.Error(), "private-") || strings.Contains(string(output), "https://") {
		t.Fatalf("raw server error escaped: %s %v", output, err)
	}
}

func TestDoctorCLITextAndOfflineHelp(t *testing.T) {
	dir := t.TempDir()
	args := []string{"--core-socket", filepath.Join(dir, "absent.sock"), "--capability-file", filepath.Join(dir, "unreadable")}
	for _, ending := range [][]string{{"doctor"}, {"doctor", "-h"}, {"help", "doctor"}} {
		var output, errors bytes.Buffer
		err := cli.Run(bounded(t), append(slices.Clone(args), ending...), cli.Streams{Out: &output, Err: &errors, In: strings.NewReader("")})
		if err != nil {
			t.Fatal(err)
		}
		if len(ending) == 1 {
			for _, want := range []string{"client.build", "not_checked runtime.connection", "Observed:", "Reason:", "Remedy:"} {
				if !strings.Contains(output.String(), want) {
					t.Fatalf("text output omitted %s: %s", want, output.String())
				}
			}
		} else if !strings.Contains(output.String()+errors.String(), "--features") && !strings.Contains(errors.String(), "-features") {
			t.Fatalf("offline doctor help missing flags: %s %s", output.String(), errors.String())
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("doctor/help created files: %v %v", entries, err)
	}
}

func TestDoctorCLIWorkspaceFlagsAndInvalidFeaturesAreOffline(t *testing.T) {
	dir := t.TempDir()
	for _, global := range []bool{false, true} {
		args := []string{"--core-socket", filepath.Join(dir, "absent.sock")}
		if global {
			args = append(args, "--workspace", "/core/workspace", "doctor", "--json", "--features", "none")
		} else {
			args = append(args, "doctor", "--workspace", "/core/workspace", "--json", "--features", "none")
		}
		var output bytes.Buffer
		if err := cli.Run(bounded(t), args, cli.Streams{Out: &output, Err: io.Discard}); err != nil {
			t.Fatal(err)
		}
		var report protocol.DoctorReport
		if err := json.Unmarshal(output.Bytes(), &report); err != nil || report.Workspace != "/core/workspace" ||
			cliDoctorCheck(t, report, "client.workspace").Status != "not_checked" {
			t.Fatalf("workspace flag scope differs: %s %v", output.String(), err)
		}
	}
	var calls atomic.Int32
	h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1) })
	for _, feature := range []string{"private-token", "auth,auth", "all,none"} {
		output, err := h.run(bounded(t), "doctor", "--json", "--features", feature)
		if err == nil || len(output) != 0 || calls.Load() != 0 || strings.Contains(err.Error(), feature) {
			t.Fatalf("invalid features reached core or were echoed: %q %v calls=%d", output, err, calls.Load())
		}
	}
	output, err := h.run(bounded(t), "doctor", "--json", "--workspace", "relative")
	if err == nil || calls.Load() != 0 || !json.Valid(output) {
		t.Fatalf("invalid workspace lost local report or reached service: %s %v", output, err)
	}
}
