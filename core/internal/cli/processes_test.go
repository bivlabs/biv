package cli_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
)

func TestCLIProcessPermissionsAndLifetimeBeyondRunCompletion(t *testing.T) {
	for _, grant := range []bool{false, true} {
		t.Run(map[bool]string{false: "no exec grant", true: "exec granted"}[grant], func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
				close(started)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				send(t, w, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}]}}`)
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			args := []string{"run", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
				"--workspace", t.TempDir(), "--prompt", "work", "--detach"}
			if grant {
				args = append(args, "--allow-exec")
			}
			out, err := h.run(ctx, args...)
			if err != nil {
				t.Fatal(err)
			}
			var run core.Run
			if err := json.Unmarshal(out, &run); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("model did not start")
			}
			out, err = h.run(ctx, "process", "start", "--run-id", string(run.ID),
				"--request-id", "pipe", "--timeout", "10", "--keep", "--", "/bin/cat")
			if !grant {
				if err == nil || len(h.engine.Processes.List()) != 0 {
					t.Fatal("process ran without exec permission")
				}
				close(release)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var record processes.Record
			if err := json.Unmarshal(out, &record); err != nil {
				t.Fatal(err)
			}
			close(release)
			if _, err := h.run(ctx, "attach", string(run.ID)); err != nil {
				t.Fatal(err)
			}
			if _, err := h.run(ctx, "process", "write", "--request-id", "input", "--text", "actual process bytes",
				"--eof", record.ID); err != nil {
				t.Fatalf("normal run completion killed the process: %v", err)
			}
			if _, err := h.run(ctx, "process", "attach", record.ID); err != nil {
				t.Fatal(err)
			}
			view, _, err := h.engine.Processes.Snapshot(record.ID, 0)
			var received []byte
			for _, event := range view.Events {
				received = append(received, event.Data...)
			}
			if err != nil || view.Process.State != processes.Completed || string(received) != "actual process bytes" {
				t.Fatalf("real process stream failed: %+v %q %v", view.Process, received, err)
			}
		})
	}
}
