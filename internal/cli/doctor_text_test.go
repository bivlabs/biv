package cli_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestDoctorCLITextIncludesCoreObservationTime(t *testing.T) {
	observed := time.Date(2026, 11, 9, 1, 2, 3, 123456789, time.UTC)
	h := newFeatureHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/capabilities" {
			sendJSON(t, w, `{"product":"biv-core","version":1,"instance_id":"fixture","features":["runtime.diagnostics.v1"]}`)
			return
		}
		report := protocol.DiagnosticReport{ObservedAt: observed, Workspace: r.URL.Query().Get("workspace"), SelectedFeatures: []string{},
			Checks: []protocol.DiagnosticCheck{
				{ID: "runtime.connection", Status: "ok", Reason: "serving", Observed: protocol.DiagnosticObservation{State: "serving", InstanceID: "fixture"}},
				{ID: "runtime.protocol", Status: "ok", Reason: "advertised_protocol", Observed: protocol.DiagnosticObservation{ProtocolVersion: 1, RuntimeFeatures: []string{protocol.DiagnosticsFeature}}},
				{ID: "runtime.configuration", Status: "not_checked", Reason: "core_unavailable"},
				{ID: "workspace", Status: "ok", Reason: "directory_present", Observed: protocol.DiagnosticObservation{State: "directory"}},
			}}
		for _, feature := range []string{"auth", "skills", "lsp", "browser"} {
			report.Checks = append(report.Checks, protocol.DiagnosticCheck{ID: feature, Status: "not_checked", Reason: "not_selected"})
		}
		if err := json.NewEncoder(w).Encode(report); err != nil {
			t.Error(err)
		}
	})
	output, err := h.run(bounded(t), "doctor", "--features", "none")
	if err != nil || !strings.Contains(string(output), observed.Format(time.RFC3339Nano)) {
		t.Fatalf("plain output lost the server observation timestamp: %s %v", output, err)
	}
	for _, want := range []string{"Running Biv:", "Configured Biv Core: not checked",
		"Connection: endpoint responded", "Runtime diagnostics: observed",
		"does not install a build or verify a complete task"} {
		if !strings.Contains(string(output), want) {
			t.Fatalf("diagnostic output lost %q: %s", want, output)
		}
	}
}
