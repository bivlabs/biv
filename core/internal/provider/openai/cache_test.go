package openai_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCachePolicyAndReportedWrites(t *testing.T) {
	for _, mode := range []provider.AuthMode{provider.APIKey, provider.OAuth} {
		for _, policy := range []provider.CachePolicy{"", provider.CacheReuse, provider.CacheProviderDefault} {
			t.Run(string(mode)+"/"+string(policy), func(t *testing.T) {
				in := input(mode)
				in.Cache, in.CacheKey = policy, "stable-session"
				client := wireClient(t, func(w http.ResponseWriter, r *http.Request) {
					var body map[string]json.RawMessage
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
						return
					}
					key := body["prompt_cache_key"]
					if policy == provider.CacheProviderDefault {
						if key != nil {
							t.Error("provider-default sent a cache directive")
						}
					} else if string(key) != `"stable-session"` {
						t.Errorf("cache key lost: %s", key)
					}
					wantAffinity := ""
					if mode == provider.OAuth && policy != provider.CacheProviderDefault {
						wantAffinity = "stable-session"
					}
					if r.Header.Get("Session-Id") != wantAffinity {
						t.Errorf("subscription cache affinity = %q, want %q", r.Header.Get("Session-Id"), wantAffinity)
					}
					if body["prompt_cache_options"] != nil || body["prompt_cache_retention"] != nil {
						t.Error("model-specific retention or prewarming was enabled")
					}
					sendEvents(t, w, `{"type":"response.completed","response":{"status":"completed","output":[],"usage":{"input_tokens":12000,"output_tokens":200,"input_tokens_details":{"cached_tokens":4000,"cache_write_tokens":7000}}}}`)
				})
				turn, err := client.Complete(t.Context(), in, nil)
				if err != nil {
					t.Fatal(err)
				}
				u := turn.Usage.Normalized
				if u == nil || u.OrdinaryInputTokens == nil || *u.OrdinaryInputTokens != 1000 ||
					u.CacheWriteTokens == nil || *u.CacheWriteTokens != 7000 || turn.Usage.CacheWriteTokens != 7000 {
					t.Fatalf("cache write accounting lost: %+v", turn.Usage)
				}
			})
		}
	}
}
