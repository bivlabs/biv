package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNativeDelegationRolesAreDeliveredInBothTaskModes(t *testing.T) {
	for _, mode := range []string{"plan", "work"} {
		text := ApplicationInstructions(mode)
		_, body, found := strings.Cut(text, DelegationPolicyHeader)
		var policy DelegationPolicy
		if !found || json.NewDecoder(strings.NewReader(body)).Decode(&policy) != nil || policy.Version != 1 {
			t.Fatalf("%s has no native delegation policy", mode)
		}
		roles := map[string]bool{}
		for _, role := range policy.Roles {
			if roles[role.Role] || len(role.Procedure) == 0 {
				t.Fatalf("duplicate or empty role procedure: %+v", role)
			}
			roles[role.Role] = true
		}
		for _, role := range []string{"development", "debugging", "refactoring", "ui", "research", "review"} {
			if !roles[role] {
				t.Fatalf("missing native specialty %s", role)
			}
		}
		if len(roles) != 6 {
			t.Fatalf("unexpected role routing: %+v", roles)
		}
	}
}
