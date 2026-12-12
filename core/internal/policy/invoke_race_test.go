//go:build race

package policy

import (
	"strings"
	"testing"
	"time"
)

func TestPolicyZeroExitDelayStillDetectsRaces(t *testing.T) {
	registry, artifact := installedPeer(t)
	result, err := registry.InvokeWithCapability(t.Context(), peerSelection(artifact, "race"), nil, "fixture-capability", new(time.Duration))
	if err == nil || result.Outcome != "failed" || result.ExitCode == nil || *result.ExitCode != 66 ||
		!strings.Contains(string(result.Stderr), "WARNING: DATA RACE") {
		t.Fatalf("zero exit delay suppressed a child race: %+v %v", result, err)
	}
}
