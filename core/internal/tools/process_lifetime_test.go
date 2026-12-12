//go:build darwin

package tools_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestProcessStartOffersKeep(t *testing.T) {
	manager, err := processes.New(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	executor := tools.Executor{Workspace: t.TempDir(), Policy: tools.Policy{Exec: true}, Processes: manager}
	for _, definition := range tools.BoundWorkspaceForTest(t, executor).Definitions() {
		if definition.Name != "process_start" {
			continue
		}
		var schema struct {
			Properties map[string]struct {
				Type string `json:"type"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(definition.Parameters, &schema); err != nil || schema.Properties["keep"].Type != "boolean" {
			t.Fatalf("process_start does not offer keep: %s %v", definition.Parameters, err)
		}
		return
	}
	t.Fatal("process_start is not offered")
}

func TestPipeProcessesAndCommandsRunPythonUnbuffered(t *testing.T) {
	for _, tc := range []struct{ name, inherited, want string }{
		{"unset", "", "[1]"},
		{"already set", "0", "[0]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PYTHONUNBUFFERED", tc.inherited)
			if tc.inherited == "" {
				os.Unsetenv("PYTHONUNBUFFERED")
			}
			manager, err := processes.New(t.Context(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := manager.Close(); err != nil {
					t.Error(err)
				}
			})
			workspace := t.TempDir()
			executor := tools.Executor{Workspace: workspace, Policy: tools.Policy{Exec: true}, Processes: manager,
				ProcessOwner: processes.Owner{RunID: "model", SessionID: "session", Workspace: workspace}}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			argv := `["/bin/sh","-c","printf '[%s]' \"${PYTHONUNBUFFERED-unset}\""]`
			output, err := tools.BoundWorkspaceForTest(t, executor).Execute(ctx, provider.ToolCall{ID: "start", Name: "process_start",
				Arguments: json.RawMessage(`{"request_id":"env","argv":` + argv + `,"timeout_seconds":5,"keep":true}`)})
			if err != nil {
				t.Fatal(err)
			}
			var record processes.Record
			if err := json.Unmarshal([]byte(output), &record); err != nil || !record.Request.Keep {
				t.Fatalf("process_start did not record keep: %s %v", output, err)
			}
			output, err = tools.BoundWorkspaceForTest(t, executor).Execute(ctx, provider.ToolCall{ID: "wait", Name: "process_wait",
				Arguments: json.RawMessage(`{"id":"` + record.ID + `","after":0}`)})
			if err != nil {
				t.Fatal(err)
			}
			var view processes.View
			if err := json.Unmarshal([]byte(output), &view); err != nil {
				t.Fatal(err)
			}
			var printed []byte
			for _, event := range view.Events {
				if event.Kind == "output" && event.Stream == "stdout" {
					printed = append(printed, event.Data...)
				}
			}
			if string(printed) != tc.want {
				t.Fatalf("pipe process saw PYTHONUNBUFFERED %q, want %q", printed, tc.want)
			}
			output, err = tools.BoundWorkspaceForTest(t, executor).Execute(ctx, provider.ToolCall{ID: "command", Name: "run_command",
				Arguments: json.RawMessage(`{"argv":` + argv + `,"timeout_seconds":5}`)})
			if err != nil {
				t.Fatal(err)
			}
			var result struct {
				Output string `json:"output"`
			}
			if err := json.Unmarshal([]byte(output), &result); err != nil || result.Output != tc.want {
				t.Fatalf("run_command saw PYTHONUNBUFFERED %q, want %q: %v", result.Output, tc.want, err)
			}
		})
	}
}
