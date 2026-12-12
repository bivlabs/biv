//go:build darwin

package tools_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestProcessStartWithoutATimeoutRunsUntilItEnds(t *testing.T) {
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
	var schema struct {
		Required []string `json:"required"`
	}
	for _, definition := range tools.BoundWorkspaceForTest(t, executor).Definitions() {
		if definition.Name == "process_start" {
			if err := json.Unmarshal(definition.Parameters, &schema); err != nil {
				t.Fatal(err)
			}
		}
	}
	if slices.Contains(schema.Required, "timeout_seconds") {
		t.Fatalf("process_start still requires timeout_seconds: %v", schema.Required)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	output, err := tools.BoundWorkspaceForTest(t, executor).Execute(ctx, provider.ToolCall{ID: "start", Name: "process_start",
		Arguments: json.RawMessage(`{"request_id":"quick","argv":["/bin/sh","-c","exit 0"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	var record processes.Record
	if err := json.Unmarshal([]byte(output), &record); err != nil || record.Request.Timeout != 0 {
		t.Fatalf("process started as %s: %v", output, err)
	}
}
