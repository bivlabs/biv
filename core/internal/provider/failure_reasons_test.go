package provider_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func httpFailure(status int, code string, header ...string) *provider.HTTPError {
	response := &http.Response{StatusCode: status, Header: http.Header{}}
	for i := 0; i+1 < len(header); i += 2 {
		response.Header.Set(header[i], header[i+1])
	}
	return provider.HTTPFailure(response, code)
}

func TestEveryFailureReasonFromRepresentativeStatusesCodesAndRoutes(t *testing.T) {
	process := &provider.Detail{Err: fmt.Errorf("%w: error_during_execution", provider.ErrRouteProcess),
		Phase: provider.PhaseProcessStart}
	absent := fmt.Errorf("%w: selected model is absent from the subscription catalog", provider.ErrModelUnavailable)
	cases := []struct {
		name   string
		err    error
		reason string
	}{
		{"429 short retry-after", httpFailure(429, "", "Retry-After", "2"), "rate_limit_short"},
		{"429 rate_limit_exceeded", httpFailure(429, "rate_limit_exceeded"), "rate_limit_short"},
		{"429 slow_down", httpFailure(429, "slow_down"), "rate_limit_short"},
		{"429 long retry-after", httpFailure(429, "", "Retry-After", "120"), "rate_limit_unknown"},
		{"429 bare", httpFailure(429, "secret-body-value"), "rate_limit_unknown"},
		{"usage limit", httpFailure(429, "usage_limit_reached"), "plan_window_used"},
		{"insufficient quota", httpFailure(429, "insufficient_quota", "Retry-After", "2"), "spend_cap"},
		{"billing error", httpFailure(400, "billing_error"), "spend_cap"},
		{"402", httpFailure(402, ""), "spend_cap"},
		{"529", httpFailure(529, ""), "overloaded"},
		{"503 overloaded", httpFailure(503, "server_is_overloaded"), "overloaded"},
		{"overloaded_error", httpFailure(529, "overloaded_error"), "overloaded"},
		{"401", httpFailure(401, ""), "auth_expired"},
		{"missing credential", provider.ErrCredentials, "auth_revoked"},
		{"signed out", fmt.Errorf("%w: %w", provider.ErrCredentials, errors.New("sign in with Claude Code")), "auth_revoked"},
		{"403", httpFailure(403, "permission_error"), "model_entitlement"},
		{"404 model", httpFailure(404, "model_not_found"), "model_entitlement"},
		{"404 not_found_error", httpFailure(404, "not_found_error"), "model_entitlement"},
		{"404 naming the model", &provider.HTTPError{Status: 404, ModelNamed: true}, "model_entitlement"},
		{"model absent from the catalog", absent, "model_entitlement"},
		{"usage not included", httpFailure(400, "usage_not_included"), "model_entitlement"},
		{"older claude code", httpFailure(400, provider.ClaudeCodeTooOld), "model_entitlement"},
		{"context code", httpFailure(400, "context_length_exceeded"), "context_overflow"},
		{"context error", provider.ErrContextOverflow, "context_overflow"},
		{"encrypted content", httpFailure(400, "invalid_encrypted_content"), "provider_state_rejected"},
		{"thinking signature", httpFailure(400, "thinking_signature_invalid"), "provider_state_rejected"},
		{"unsupported content", httpFailure(400, "unsupported_content_type"), "image_rejected"},
		{"invalid image", httpFailure(400, "invalid_image"), "image_rejected"},
		{"invalid prompt", httpFailure(400, "invalid_prompt"), "policy_refusal"},
		{"content policy", httpFailure(400, "content_policy_violation"), "policy_refusal"},
		{"400", httpFailure(400, "invalid_request_error"), "bad_request"},
		{"404 other", httpFailure(404, ""), "bad_request"},
		{"409", httpFailure(409, ""), "bad_request"},
		{"413", httpFailure(413, "request_too_large"), "bad_request"},
		{"422", httpFailure(422, ""), "bad_request"},
		{"invalid input", provider.ErrInvalidInput, "bad_request"},
		{"output limit", provider.ErrOutputLimit, "bad_request"},
		{"cut stream", provider.ErrIncompleteStream, "stream_cut"},
		{"stalled stream", errors.Join(provider.ErrStreamIdle, provider.ErrIncompleteStream), "stream_stall"},
		{"500 api_error", httpFailure(500, "api_error"), "server_error"},
		{"502", httpFailure(502, ""), "server_error"},
		{"503 bare", httpFailure(503, ""), "server_error"},
		{"route process", process, "route_process_failed"},
		{"unknown transport", errors.New("transport outcome unknown"), "unknown"},
		{"418", httpFailure(418, ""), "unknown"},
		{"cancelled", context.Canceled, ""},
		{"deadline", context.DeadlineExceeded, ""},
	}
	seen := map[string]bool{}
	for _, test := range cases {
		failure := provider.Classify(test.err)
		if failure.Reason != test.reason {
			t.Errorf("%s: reason %q, want %q", test.name, failure.Reason, test.reason)
		}
		seen[failure.Reason] = true
	}
	for _, reason := range provider.Reasons {
		if !seen[reason] {
			t.Errorf("no case produces %q", reason)
		}
	}
	if len(provider.Reasons) != 18 {
		t.Fatalf("the contract has 18 reasons, not %d", len(provider.Reasons))
	}
	if failure := provider.Classify(process); failure.Phase != provider.PhaseProcessStart || failure.Category != "unknown" {
		t.Fatalf("a route's phase was lost or its category changed: %+v", failure)
	}
	if failure := provider.Classify(absent); failure.Category != "invalid_input" || !errors.Is(absent, provider.ErrInvalidInput) ||
		absent.Error() != "invalid provider input: selected model is absent from the subscription catalog" {
		t.Fatalf("an absent model changed category, wrapping or text: %+v %v", failure, absent)
	}
	if failure := provider.Classify(&provider.HTTPError{Status: 400, ModelNamed: true}); failure.Reason != "bad_request" {
		t.Fatalf("a 400 naming a model became %q", failure.Reason)
	}
}

func TestProviderCodesKeepDocumentedWordsAndOnlyDigestTheRest(t *testing.T) {
	documented := provider.Classify(httpFailure(404, "not_found_error", "Request-Id", "req_011CT9fixture"))
	if documented.ProviderCode != "not_found_error" || documented.RequestID != "req_011CT9fixture" {
		t.Fatalf("documented code or request id lost: %+v", documented)
	}
	secret := "sk-" + "ant-secret-body-value"
	unknown := provider.Classify(httpFailure(429, secret, "X-Request-Id", "bad id with spaces"))
	if strings.Contains(unknown.ProviderCode, "secret") || !strings.HasPrefix(unknown.ProviderCode, "sha256:") ||
		!strings.HasSuffix(unknown.ProviderCode, fmt.Sprintf(":%d", len(secret))) || unknown.RequestID != "" {
		t.Fatalf("an unknown code escaped as text or a malformed request id survived: %+v", unknown)
	}
	if unknown.Code != "" || unknown.Category != "rate_limit" {
		t.Fatalf("the fixed code or category changed: %+v", unknown)
	}
	if !slices.Contains(provider.Reasons, unknown.Reason) {
		t.Fatalf("reason %q is not a contract word", unknown.Reason)
	}
}
