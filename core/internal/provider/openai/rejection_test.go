package openai_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestRefusedRequestsLeaveTheBoundaryAsFixedCodesOnly(t *testing.T) {
	for _, test := range []struct {
		name, body, code string
		status           int
		droppable        bool
	}{
		{"provider code", `{"error":{"code":"invalid_encrypted_content","message":"synthetic-secret-echo"}}`, "invalid_encrypted_content", 400, true},
		{"stale reasoning code", `{"error":{"code":"thinking_signature_invalid"}}`, "thinking_signature_invalid", 400, true},
		{"words only", `{"error":{"type":"invalid_request_error","message":"The encrypted content for item rs_1 could not be verified. synthetic-secret-echo"}}`, "invalid_encrypted_content", 400, true},
		{"another caller", `{"error":{"message":"encrypted_content was not issued to this caller"}}`, "invalid_encrypted_content", 400, true},
		{"blocked with a code", `{"error":{"code":"invalid_prompt","message":"Request blocked."}}`, "invalid_prompt", 400, false},
		{"blocked without a code", `{"error":{"message":"Request blocked."}}`, "invalid_prompt", 400, false},
		{"bare detail", `{"detail":"Unsupported content type"}`, "unsupported_content_type", 400, false},
		{"structured detail", `{"detail":[{"loc":["body"],"msg":"synthetic-secret-echo"}]}`, "", 400, false},
		{"other words", `{"error":{"type":"invalid_request_error","message":"synthetic-secret-echo mentions request blocked later"}}`, "", 400, false},
		{"not a refusal", `{"error":{"message":"The encrypted content for item rs_1 could not be verified."}}`, "", 500, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				if _, err := io.WriteString(w, test.body); err != nil {
					t.Error(err)
				}
			})
			_, err := client.Complete(t.Context(), input(provider.OAuth), nil)
			var refused *provider.HTTPError
			if !errors.As(err, &refused) || refused.Code != test.code || strings.Contains(err.Error(), "synthetic-secret-echo") {
				t.Fatalf("read as %+v from %v, want code %q", refused, err, test.code)
			}
			if failure := provider.Classify(err); failure.StateRejected != test.droppable {
				t.Fatalf("classified as %+v", failure)
			}
		})
	}
}

func TestAMissingModelIsAModelEntitlementWithoutItsWords(t *testing.T) {
	for _, test := range []struct {
		name, body, reason, providerCode string
		status                           int
	}{
		{"model_not_found", `{"error":{"message":"The model synthetic-secret-echo does not exist.","type":"invalid_request_error","code":"model_not_found"}}`, "model_entitlement", "model_not_found", 404},
		{"words only", `{"error":{"message":"The model synthetic-secret-echo does not exist.","type":"invalid_request_error"}}`, "model_entitlement", "", 404},
		{"detail", `{"detail":"The synthetic-secret-echo model is not available."}`, "model_entitlement", "", 404},
		{"other 404", `{"detail":"Not Found"}`, "bad_request", "", 404},
		{"chatgpt account", `{"detail":"The 'gpt-nonexistent-9' model is not supported when using Codex with a ChatGPT account.","error":{"type":"invalid_request_error","code":"model_not_found","message":"The 'gpt-nonexistent-9' model is not supported when using Codex with a ChatGPT account."}}`, "model_entitlement", "model_not_found", 400},
		{"other code in the same shape", `{"detail":"synthetic-secret-echo","error":{"type":"invalid_request_error","code":"invalid_image","message":"synthetic-secret-echo"}}`, "image_rejected", "invalid_image", 400},
		{"plain 400 naming a model", `{"error":{"message":"The model synthetic-secret-echo is not supported.","type":"invalid_request_error"}}`, "bad_request", "", 400},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				if _, err := io.WriteString(w, test.body); err != nil {
					t.Error(err)
				}
			})
			_, err := client.Complete(t.Context(), input(provider.OAuth), nil)
			failure := provider.Classify(err)
			if failure.Reason != test.reason || failure.Category != "invalid_input" || failure.Code != "" ||
				failure.ProviderCode != test.providerCode || failure.Status != test.status ||
				strings.Contains(err.Error(), "synthetic-secret-echo") || strings.Contains(err.Error(), "gpt-nonexistent-9") {
				t.Fatalf("read as %+v from %v", failure, err)
			}
		})
	}
	catalog := wireClient(t, func(w http.ResponseWriter, _ *http.Request) {
		if _, err := io.WriteString(w, `{"models":[{"slug":"other-model"}]}`); err != nil {
			t.Error(err)
		}
	})
	_, err := catalog.DescribeModel(t.Context(), "absent", input(provider.OAuth).Credential)
	if failure := provider.Classify(err); !errors.Is(err, provider.ErrInvalidInput) ||
		failure.Category != "invalid_input" || failure.Reason != "model_entitlement" {
		t.Fatalf("a model absent from the subscription catalog read as %+v from %v", failure, err)
	}
}
