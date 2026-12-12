package protocol

import (
	"fmt"
	"strings"
)

func DoctorOverview(report DoctorReport) []string {
	version := strings.TrimSpace(report.ClientVersion)
	if version == "" {
		version = "not identified"
	}
	lines := []string{"Running Biv: " + version}
	runtime := "not checked"
	connection := "not checked"
	warnings, failures, unchecked := 0, 0, 0
	for _, check := range report.Checks {
		switch check.Status {
		case "warning":
			warnings++
		case "error":
			failures++
		case "not_checked":
			unchecked++
		}
		if check.ID == "setup.biv-core" {
			runtime = "not confirmed"
			if check.Status == "ok" {
				runtime = check.Observed.Version
				if runtime == "" {
					runtime = "pinned executable checked"
				}
			}
		}
		if check.ID == "client.connection" {
			if check.Status == "ok" {
				connection = "endpoint responded"
			} else if check.Status == "warning" || check.Status == "error" {
				connection = "not available"
			}
		}
	}
	lines = append(lines, "Configured Biv Core: "+runtime, "Connection: "+connection)
	if report.CoreObservedAt != nil {
		lines = append(lines, "Runtime diagnostics: observed")
	} else {
		lines = append(lines, "Runtime diagnostics: not confirmed")
	}
	lines = append(lines, fmt.Sprintf("Checks needing attention: %d errors · %d warnings · %d not checked", failures, warnings, unchecked))
	return append(lines, "This inspection does not install a build or verify a complete task.")
}
