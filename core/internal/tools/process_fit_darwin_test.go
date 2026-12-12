//go:build darwin

package tools_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
)

func TestModelTerminalOpensAtTheScreensSize(t *testing.T) {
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
	if err := manager.Fit(ctx, "session", 100, 30); err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(processes.Start{RequestID: "tty", PTY: true, Cols: 80, Rows: 24, Timeout: 10,
		Argv: []string{"/bin/stty", "size"}})
	if err != nil {
		t.Fatal(err)
	}
	output, err := tools.BoundWorkspaceForTest(t, executor).Execute(ctx, provider.ToolCall{ID: "start", Name: "process_start", Arguments: args})
	var process processes.Record
	if err != nil || json.Unmarshal([]byte(output), &process) != nil {
		t.Fatalf("PTY start: %s %v", output, err)
	}
	if process.Cols != 100 || process.Rows != 30 || process.Request.Cols != 80 || process.Request.Rows != 24 {
		t.Fatalf("the model's terminal did not open at the screen's size: %+v", process)
	}
	output, err = tools.BoundWorkspaceForTest(t, executor).Execute(ctx, provider.ToolCall{ID: "wait", Name: "process_wait",
		Arguments: []byte(`{"id":"` + process.ID + `","after":0}`)})
	var view processes.View
	if err != nil || json.Unmarshal([]byte(output), &view) != nil || view.Process.State != processes.Completed {
		t.Fatalf("PTY result: %s %v", output, err)
	}
	var text strings.Builder
	for _, event := range view.Events {
		text.Write(event.Data)
	}
	if strings.TrimSpace(text.String()) != "30 100" {
		t.Fatalf("the kernel size seen by the command: %q", text.String())
	}
}
