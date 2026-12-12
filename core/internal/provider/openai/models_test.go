package openai_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestModelMetadataSeparatesPublicIdentityFromSubscriptionCapacity(t *testing.T) {
	for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
		t.Run(string(mode), func(t *testing.T) {
			body := `{"id":"fixture-model","object":"model","owned_by":"fixture","future_capacity":123456}`
			if mode == provider.OAuth {
				body = `{"models":[{"slug":"fixture-model","context_window":200000,"max_context_window":400000,"effective_context_window_percent":95,"future":{"preserved":true}}],"unknown_envelope":42}`
			}
			client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic-access" {
					t.Error("metadata did not use the explicit credential")
				}
				if mode == provider.OAuth {
					if r.Host != "chatgpt.com" || r.URL.Path != "/backend-api/codex/models" ||
						r.URL.Query().Get("client_version") != "99.99.99" || r.Header.Get("ChatGPT-Account-Id") != "fixture-account" {
						t.Error("subscription metadata route changed")
					}
				} else if r.Host != "api.openai.com" || r.URL.Path != "/v1/models/fixture-model" || r.Header.Get("ChatGPT-Account-Id") != "" {
					t.Error("API metadata used subscription routing")
				}
				if _, err := fmt.Fprint(w, body); err != nil {
					t.Error(err)
				}
			})
			info, err := client.DescribeModel(t.Context(), "fixture-model", input(mode).Credential)
			if err != nil || string(info.Native) != body || info.RequestedModel != "fixture-model" || info.Auth != mode {
				t.Fatalf("metadata identity/native fields lost: %+v %v", info, err)
			}
			if mode == provider.APIKey && (info.ContextWindowTokens != nil || info.MaxOutputTokens != nil) {
				t.Fatal("public model identity was turned into guessed capacity")
			}
			if mode == provider.OAuth && (info.ContextWindowTokens == nil || *info.ContextWindowTokens != 200000 ||
				info.MaxContextWindowTokens == nil || *info.MaxContextWindowTokens != 400000 ||
				info.EffectiveInputPercent == nil || *info.EffectiveInputPercent != 95 || info.Counting != "") {
				t.Fatalf("subscription capacity or counting support misrepresented: %+v", info)
			}
		})
	}
}
