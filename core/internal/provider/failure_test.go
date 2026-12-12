package provider_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestHTTPRecoveryHonorsRateHeadersAndRejectsBudgetErrors(t *testing.T) {
	for _, test := range []struct {
		code     string
		header   string
		retry    bool
		category string
	}{
		{"", "", false, "rate_limit"},
		{"", "2", true, "rate_limit"},
		{"rate_limit_exceeded", "", true, "rate_limit"},
		{"insufficient_quota", "2", false, "budget"},
		{"enforced_spend_limit_reached", "", false, "budget"},
		{"secret-body-value", "invalid", false, "rate_limit"},
	} {
		response := &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": []string{test.header}}}
		cause := provider.HTTPFailure(response, test.code)
		failure := provider.Classify(cause)
		if failure.Retryable != test.retry || failure.Category != test.category {
			t.Fatalf("incorrect recovery action for %q/%q: %+v", test.code, test.header, failure)
		}
		if test.header == "2" && (!failure.HasDelay || failure.Delay != 2*time.Second) {
			t.Fatal("Retry-After was not retained")
		}
		if test.code == "secret-body-value" && cause.Code != "" {
			t.Fatal("untrusted error code escaped the provider boundary")
		}
	}
}

func TestOnlyNamedRefusalsOfProviderStateAreMarkedForADrop(t *testing.T) {
	for code, want := range map[string]bool{
		"invalid_encrypted_content": true, "thinking_signature_invalid": true, "thinking_block_rejected": true,
		"invalid_prompt": false, "unsupported_content_type": false, "secret-body-value": false,
	} {
		cause := provider.HTTPFailure(&http.Response{StatusCode: 400, Header: http.Header{}}, code)
		failure := provider.Classify(cause)
		if failure.StateRejected != want || failure.Category != "invalid_input" || failure.Retryable ||
			(code == "secret-body-value") != (cause.Code == "") {
			t.Fatalf("%q classified as %+v with code %q", code, failure, cause.Code)
		}
	}
	server := provider.HTTPFailure(&http.Response{StatusCode: 500, Header: http.Header{}}, "invalid_encrypted_content")
	if provider.Classify(server).StateRejected {
		t.Fatal("a server failure was taken for a refusal of provider state")
	}
}
