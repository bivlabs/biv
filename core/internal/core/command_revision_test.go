package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCommandObservationRevisionStaysWithItsCommand(t *testing.T) {
	for _, scenario := range []string{"same-command", "different-command", "different-workspace", "different-timeout", "fresh-command"} {
		t.Run(scenario, func(t *testing.T) {
			f := newObsFixture(t)
			f.file("route.txt", "ALPHA\n")
			f.j.evidenceBytes = (32 << 20) - (8 << 20)
			first := provider.ToolCall{ID: "first", Name: "run_command", Arguments: []byte(
				`{"argv":["/usr/bin/true"],"timeout_seconds":10,"observe":{"paths":["route.txt"],"graph_plan":{"required_inputs":["route.txt"]}}}`)}
			var rejection *commandObservationError
			if err := f.execute(first); !errors.As(err, &rejection) || rejection.Sequence == 0 {
				t.Fatalf("missing pre-execution rejection: %v", err)
			}
			f.j.evidenceBytes = 0
			argv, timeout := []string{"/usr/bin/true"}, 10
			observe := map[string]any{
				"paths":            []string{"route.txt", "night.txt"},
				"graph_plan":       map[string]any{"required_inputs": []string{"route.txt"}},
				"revises_sequence": rejection.Sequence,
			}
			switch scenario {
			case "different-command", "fresh-command":
				argv = []string{"/bin/cp", "route.txt", "night.txt"}
				if scenario == "fresh-command" {
					delete(observe, "revises_sequence")
				}
			case "different-timeout":
				timeout++
			case "different-workspace":
				f.r.run.Request.Workspace = t.TempDir()
				f.x.Workspace = f.r.run.Request.Workspace
				f.file("route.txt", "ALPHA\n")
			}
			args, err := json.Marshal(map[string]any{"argv": argv, "timeout_seconds": timeout, "observe": observe})
			if err != nil {
				t.Fatal(err)
			}
			err = f.execute(provider.ToolCall{ID: "next", Name: "run_command", Arguments: args})
			allowed := scenario == "same-command" || scenario == "fresh-command"
			if allowed && err != nil || !allowed && !errors.Is(err, ErrConflict) {
				t.Fatalf("revision boundary: allowed=%v err=%v", allowed, err)
			}
			_, events, _, err := f.j.snapshot(0)
			if err != nil {
				t.Fatal(err)
			}
			started, finished := 0, 0
			for _, event := range events {
				switch event.Kind {
				case "command_started":
					started++
				case "command_finished":
					finished++
				}
			}
			want := 0
			if allowed {
				want = 1
			}
			if started != want || finished != want {
				t.Fatalf("command effects: started=%d finished=%d want=%d", started, finished, want)
			}
			for _, name := range []string{"route.txt", "night.txt"} {
				data, err := os.ReadFile(filepath.Join(f.x.Workspace, name))
				if name == "route.txt" || scenario == "fresh-command" {
					if err != nil || string(data) != "ALPHA\n" {
						t.Fatalf("%s changed incorrectly: %q %v", name, data, err)
					}
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("rejected revision created %s: %v", name, err)
				}
			}
		})
	}
}
