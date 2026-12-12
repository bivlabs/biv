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

func TestAdvertisedPTYToolRunsWithTerminalInputAndOutput(t *testing.T) {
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
		Properties map[string]struct {
			Type    string `json:"type"`
			Minimum int    `json:"minimum"`
			Maximum int    `json:"maximum"`
		} `json:"properties"`
	}
	for _, definition := range tools.BoundWorkspaceForTest(t, executor).Definitions() {
		if definition.Name == "process_start" {
			if err := json.Unmarshal(definition.Parameters, &schema); err != nil {
				t.Fatal(err)
			}
		}
	}
	if schema.Properties["pty"].Type != "boolean" || schema.Properties["cols"].Minimum != 1 ||
		schema.Properties["cols"].Maximum != 500 || schema.Properties["rows"].Minimum != 1 ||
		schema.Properties["rows"].Maximum != 200 {
		t.Fatalf("model cannot request a bounded PTY through its advertised schema: %+v", schema.Properties)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	args, err := json.Marshal(processes.Start{RequestID: "tty", PTY: true, Cols: 80, Rows: 24, Timeout: 10,
		Argv: []string{"/bin/sh", "-c", `test -t 0 && test -t 1 || exit 11; printf 'READY\n'; IFS= read -r value; printf 'ACCEPTED:%s\n' "$value"`}})
	if err != nil {
		t.Fatal(err)
	}
	output, err := tools.BoundWorkspaceForTest(t, executor).Execute(ctx, provider.ToolCall{ID: "start", Name: "process_start", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	var process processes.Record
	if err := json.Unmarshal([]byte(output), &process); err != nil || !process.Request.PTY {
		t.Fatalf("PTY start: %s %v", output, err)
	}
	for {
		view, changed, err := manager.Snapshot(process.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		for _, event := range view.Events {
			text.Write(event.Data)
		}
		if strings.Contains(text.String(), "READY") {
			break
		}
		if view.Process.State != processes.Running {
			t.Fatalf("terminal check failed before input: %+v %q", view.Process, text.String())
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("PTY did not become ready", ctx.Err())
		}
	}
	input := []byte(`{"id":"` + process.ID + `","request_id":"input","text":"answer\n","eof":false}`)
	if _, err := tools.BoundWorkspaceForTest(t, executor).Execute(ctx, provider.ToolCall{ID: "input", Name: "process_input", Arguments: input}); err != nil {
		t.Fatal(err)
	}
	output, err = tools.BoundWorkspaceForTest(t, executor).Execute(ctx, provider.ToolCall{ID: "wait", Name: "process_wait",
		Arguments: []byte(`{"id":"` + process.ID + `","after":0}`)})
	var view processes.View
	if err != nil || json.Unmarshal([]byte(output), &view) != nil || view.Process.State != processes.Completed ||
		view.Process.ExitCode == nil || *view.Process.ExitCode != 0 {
		t.Fatalf("PTY result: %s %v", output, err)
	}
	var text strings.Builder
	for _, event := range view.Events {
		text.Write(event.Data)
	}
	if !strings.Contains(text.String(), "ACCEPTED:answer") {
		t.Fatalf("terminal input was not consumed: %q", text.String())
	}
}
