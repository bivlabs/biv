package protocol

import (
	"strings"
	"testing"
	"time"
)

func TestDoctorOverviewKeepsBuildConnectionAndVerificationSeparate(t *testing.T) {
	at := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	for _, connected := range []bool{false, true} {
		report := DoctorReport{ClientVersion: "candidate-client", Checks: []DiagnosticCheck{
			{ID: "setup.biv-core", Status: "ok", Observed: DiagnosticObservation{Version: "configured-engine"}},
			{ID: "client.connection", Status: "warning"}, {ID: "auth", Status: "not_checked"},
		}}
		if connected {
			report.Checks[1].Status = "ok"
			report.CoreObservedAt = &at
		}
		text := strings.Join(DoctorOverview(report), "\n")
		for _, want := range []string{"Running Biv: candidate-client", "Configured Biv Core: configured-engine",
			"1 not checked", "does not install a build or verify a complete task"} {
			if !strings.Contains(text, want) {
				t.Fatalf("connected=%t missing %q: %s", connected, want, text)
			}
		}
		if connected != strings.Contains(text, "Connection: endpoint responded") ||
			connected != strings.Contains(text, "Runtime diagnostics: observed") {
			t.Fatalf("configured build implied a connection or verification: %s", text)
		}
	}
	text := strings.Join(DoctorOverview(DoctorReport{}), "\n")
	if !strings.Contains(text, "Running Biv: not identified") ||
		!strings.Contains(text, "Configured Biv Core: not checked") ||
		!strings.Contains(text, "Runtime diagnostics: not confirmed") {
		t.Fatalf("missing observations were presented as confirmed: %s", text)
	}
}
