package policy

import (
	"errors"
	"strings"
	"testing"
)

func TestPolicyPrivateCapabilityRequiresBoundedOpaqueValue(t *testing.T) {
	registry, artifact := installedPeer(t)
	for _, token := range []string{"", strings.Repeat("x", MaxCapabilityBytes+1), "secret\nvalue", "secret\x00value"} {
		result, err := registry.InvokeWithCapability(t.Context(), peerSelection(artifact, "echo"), nil, token, nil)
		if !errors.Is(err, ErrInvalid) || result.Outcome != "not_started" || !result.StartedAt.IsZero() {
			t.Fatal("invalid capability reached a policy process")
		}
		if token != "" && strings.Contains(err.Error(), token) {
			t.Fatal("invalid capability was echoed in an error")
		}
	}
}
