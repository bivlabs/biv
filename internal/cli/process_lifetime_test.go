package cli_test

import (
	"testing"

	"github.com/bivlabs/biv/internal/cli"
)

func TestHeadlessRunsEndTheirProcesses(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"run", []string{"run"}},
		{"run detached", []string{"run", "--detach"}},
		{"plan detached", []string{"plan", "--detach"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := completedCore()
			args := append(tc.args, "--provider", "openai", "--auth", "oauth", "--model", "m",
				"--prompt", "serve the page", "--workspace", "/core/work")
			if _, err := core.serve(t).run(bounded(t), args...); cli.ExitCode(err) != cli.ExitCompleted {
				t.Fatalf("exit %d: %v", cli.ExitCode(err), err)
			}
			core.mu.Lock()
			defer core.mu.Unlock()
			if raw := core.requests[0]["end_processes_with_run"]; string(raw) != "true" {
				t.Fatalf("end_processes_with_run = %s, want true", raw)
			}
		})
	}
}
