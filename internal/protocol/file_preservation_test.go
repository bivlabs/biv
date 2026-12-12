package protocol

import (
	"strings"
	"testing"
)

func TestFilePreservationPolicyReachesEveryTaskEntry(t *testing.T) {
	for name, text := range map[string]string{
		"plan":          ApplicationInstructions("plan"),
		"investigation": AgentInvestigationInstructions(),
		"build":         ApplicationInstructions("work"),
		"agent":         AgentPlanInstructions(),
	} {
		for _, contract := range []string{
			"If append_file is available",
			"only the new suffix and expected_sha256",
			"never reconstruct an unchanged document",
			"read_evidence_file when available",
			"separately labeled current_target hash",
			"restore_baseline true",
			"content_not_retained",
		} {
			if !strings.Contains(text, contract) {
				t.Fatalf("%s entry lost file preservation contract %q", name, contract)
			}
		}
	}
}
