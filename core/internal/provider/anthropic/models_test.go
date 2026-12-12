package anthropic_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestModelMetadataRetainsLimitsCapabilitiesAndSelectedAuth(t *testing.T) {
	for _, mode := range []provider.AuthMode{provider.APIKey} {
		t.Run(string(mode), func(t *testing.T) {
			body := `{"id":"fixture","type":"model","max_input_tokens":200000,"max_tokens":64000,"capabilities":{"thinking":{"supported":true},"future":{"value":42}},"lifecycle":"active","unknown":"retained"}`
			client := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/models/fixture" {
					t.Error("wrong model metadata request")
				}
				if mode == provider.APIKey && (r.Header.Get("X-Api-Key") != "fixture-access" || r.Header.Get("Authorization") != "") {
					t.Error("API-key metadata changed auth route")
				}
				if _, err := fmt.Fprint(w, body); err != nil {
					t.Error(err)
				}
			})
			info, err := client.DescribeModel(t.Context(), "fixture", input(mode).Credential)
			if err != nil || info.ContextWindowTokens == nil || *info.ContextWindowTokens != 200000 ||
				info.MaxOutputTokens == nil || *info.MaxOutputTokens != 64000 || string(info.Native) != body ||
				info.Counting != provider.ProviderEstimate || info.Lifecycle != "active" {
				t.Fatalf("metadata contract lost: %+v %v", info, err)
			}
		})
	}
}
