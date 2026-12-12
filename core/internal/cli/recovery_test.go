package cli_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCLIRetriesSameOAuthRouteAfterOnePersistedRefresh(t *testing.T) {
	for _, name := range []provider.Name{provider.OpenAI} {
		t.Run(string(name), func(t *testing.T) {
			var calls, refreshes atomic.Int32
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Error(err)
					return
				}
				if strings.HasSuffix(r.URL.Path, "/oauth/token") {
					refreshes.Add(1)
					if _, err := fmt.Fprint(w, `{"access_token":"refreshed-fixture","refresh_token":"rotated-fixture","expires_in":3600,"token_type":"Bearer"}`); err != nil {
						t.Error(err)
					}
					return
				}
				if calls.Add(1) == 1 {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if r.Header.Get("Authorization") != "Bearer refreshed-fixture" || r.Header.Get("X-Api-Key") != "" {
					http.Error(w, "refresh did not preserve OAuth routing", http.StatusBadRequest)
					return
				}
				send(t, w, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}]}}`)
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			_, err := h.run(ctx, "run", "--provider", string(name), "--auth", "oauth", "--model", "fixture",
				"--workspace", t.TempDir(), "--prompt", "work", "--retries", "1")
			if err != nil || calls.Load() != 2 || refreshes.Load() != 1 {
				t.Fatalf("same-account OAuth recovery failed: %v calls=%d refreshes=%d", err, calls.Load(), refreshes.Load())
			}
		})
	}
}
