package cli_test

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestRunEndsItsProcessesWithTheRunAttachedOrDetached(t *testing.T) {
	for _, detached := range []bool{false, true} {
		t.Run(map[bool]string{false: "attached", true: "detached"}[detached], func(t *testing.T) {
			h := newHarness(t, func(w http.ResponseWriter, _ *http.Request) {
				send(t, w, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}]}}`)
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			args := []string{"run", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
				"--workspace", t.TempDir(), "--prompt", "work", "--request-id", "one-shot"}
			if detached {
				args = append(args, "--detach")
			}
			if _, err := h.run(ctx, args...); err != nil {
				t.Fatal(err)
			}
			runs := h.engine.List()
			if len(runs) != 1 || runs[0].Request.RequestID != "one-shot" || !runs[0].Request.EndProcessesWithRun {
				t.Fatalf("biv-core run did not ask to end its processes with the run: %+v", runs)
			}
		})
	}
}
