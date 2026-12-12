package anthropic_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestHTTPFailuresAreRedactedAndNeverRetried(t *testing.T) {
	for _, status := range []int{302, 400, 401, 403, 429, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			client := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Location", "https://api.anthropic.com/v1/messages")
				w.WriteHeader(status)
				if _, err := fmt.Fprint(w, `{"error":"fixture-secret","access_token":"fixture-secret"}`); err != nil {
					t.Error(err)
				}
			})
			_, err := client.Complete(context.Background(), input(provider.APIKey), nil)
			var failure *provider.HTTPError
			if !errors.As(err, &failure) || failure.Status != status || calls.Load() != 1 ||
				strings.Contains(err.Error(), "fixture-secret") {
				t.Fatalf("unsafe or incorrect HTTP failure: %v; calls=%d", err, calls.Load())
			}
			if errors.Is(err, provider.ErrAuthentication) != (status == 401 || status == 403) {
				t.Fatal("incorrect authentication error classification")
			}
		})
	}
}

func TestARefusedThinkingBlockIsNamedWithoutItsWords(t *testing.T) {
	for _, test := range []struct{ message, code string }{
		{"messages.1.content.0: Invalid `signature` in `thinking` block fixture-secret", "thinking_block_rejected"},
		{"`thinking` blocks cannot be modified fixture-secret", "thinking_block_rejected"},
		{"Invalid `data` in `redacted_thinking` block", "thinking_block_rejected"},
		{"messages.3.content.0.thinking: unexpected value fixture-secret", "thinking_block_rejected"},
		{"messages.1.content.0.type: Expected `thinking` or `redacted_thinking`, but found `text`. When `thinking` is enabled, a final `assistant` message must start with a thinking block fixture-secret", ""},
		{"thinking.budget_tokens: fixture-secret is too large", ""},
		{"Invalid signature in request fixture-secret", ""},
	} {
		client := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			err := json.NewEncoder(w).Encode(map[string]any{"type": "error",
				"error": map[string]string{"type": "invalid_request_error", "message": test.message}})
			if err != nil {
				t.Error(err)
			}
		})
		_, err := client.Complete(context.Background(), input(provider.APIKey), nil)
		var refused *provider.HTTPError
		if !errors.As(err, &refused) || refused.Code != test.code || strings.Contains(err.Error(), "fixture-secret") ||
			provider.Classify(err).StateRejected != (test.code != "") {
			t.Fatalf("%q read as %+v from %v, want code %q", test.message, refused, err, test.code)
		}
	}
}

func TestAMissingModelIsAModelEntitlementWithoutItsWords(t *testing.T) {
	for _, test := range []struct{ kind, message, reason string }{
		{"not_found_error", "model: claude-nonexistent-9", "model_entitlement"},
		{"fixture_error", "The model claude-nonexistent-9 is not available", "model_entitlement"},
		{"fixture_error", "Not found", "bad_request"},
	} {
		client := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			err := json.NewEncoder(w).Encode(map[string]any{"type": "error",
				"error": map[string]string{"type": test.kind, "message": test.message}})
			if err != nil {
				t.Error(err)
			}
		})
		_, err := client.Complete(context.Background(), input(provider.APIKey), nil)
		failure := provider.Classify(err)
		if failure.Reason != test.reason || failure.Category != "invalid_input" || failure.Code != "" ||
			strings.Contains(err.Error(), "nonexistent") {
			t.Fatalf("%s %q read as %+v from %v", test.kind, test.message, failure, err)
		}
	}
}

func TestTheClaudeSubscriptionIsRefusedBeforeAnyRequest(t *testing.T) {
	client := fixture(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a Claude subscription request reached the network")
		w.WriteHeader(http.StatusInternalServerError)
	})
	ctx, in := context.Background(), input(provider.OAuth)
	_, complete := client.Complete(ctx, in, nil)
	_, compact := client.Compact(ctx, in)
	_, catalog := client.ModelCatalog(ctx, in.Credential)
	_, describe := client.DescribeModel(ctx, in.Model, in.Credential)
	_, begin := client.BeginOAuth("")
	_, exchange := client.ExchangeOAuth(ctx, provider.Login{}, "fixture-code")
	_, refresh := client.RefreshOAuth(ctx, provider.Credential{Mode: provider.OAuth, RefreshToken: "fixture-refresh"})
	for i, err := range []error{complete, compact, catalog, describe, begin, exchange, refresh, client.OAuthOff()} {
		if !errors.Is(err, provider.ErrClaudeCodeRouteOff) {
			t.Fatalf("entry %d took the Claude subscription: %v", i, err)
		}
	}
	if _, err := client.CountTokens(ctx, in); !errors.Is(err, provider.ErrTokenCounting) || client.TokenCounting(provider.OAuth) != "" {
		t.Fatalf("token counting took the Claude subscription: %v", err)
	}
}
