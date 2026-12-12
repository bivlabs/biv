package core

import (
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestEachReasonHasItsDefaultAction(t *testing.T) {
	cases := map[string]struct {
		decision string
		want     string
	}{
		"rate_limit_short":        {"retry", "wait_retry"},
		"plan_window_used":        {"stop", "stop_owner"},
		"spend_cap":               {"stop", "stop_owner"},
		"overloaded":              {"retry", "wait_retry"},
		"rate_limit_unknown":      {"stop", "stop_owner"},
		"auth_expired":            {"refresh", "refresh"},
		"auth_revoked":            {"stop", "stop_owner"},
		"model_entitlement":       {"stop", "stop_owner"},
		"context_overflow":        {"compact", "compact"},
		"provider_state_rejected": {"drop_provider_state", "drop_state"},
		"image_rejected":          {"stop", "stop_owner"},
		"policy_refusal":          {"stop", "stop_owner"},
		"bad_request":             {"stop", "stop_owner"},
		"stream_cut":              {"retry", "retry"},
		"stream_stall":            {"retry", "retry"},
		"server_error":            {"retry", "wait_retry"},
		"route_process_failed":    {"stop", "stop_owner"},
		"unknown":                 {"stop", "stop_owner"},
	}
	if len(cases) != len(provider.Reasons) {
		t.Fatalf("%d reasons covered of %d", len(cases), len(provider.Reasons))
	}
	for _, reason := range provider.Reasons {
		test, ok := cases[reason]
		if !ok {
			t.Fatalf("reason %q has no default action", reason)
		}
		if got := failureAction(test.decision, test.decision, false, reason); got != test.want {
			t.Errorf("%s: %s, want %s", reason, got, test.want)
		}
	}
	if got := failureAction("stop", "retry", true, "server_error"); got != "wait_retry" {
		t.Fatalf("an exhausted retry lost the recovery it could not repeat: %s", got)
	}
	if got := failureAction("stop", "refresh", true, "auth_expired"); got != "refresh" {
		t.Fatalf("an exhausted refresh lost its action: %s", got)
	}
}
