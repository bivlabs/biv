package core_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestChildrenAndManagedProcessesUseTheParentExecutionPath(t *testing.T) {
	base := t.TempDir()
	pathCommand(t, base, "cloudflared", "parent-path")
	t.Setenv("PATH", base)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	engine := lifetimeEngine(t, func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "child" {
			if in.Messages[len(in.Messages)-1].Role == provider.ToolRole {
				return provider.Turn{Text: "child done"}, nil
			}
			return provider.Turn{ToolCalls: []provider.ToolCall{
				{ID: "probe", Name: "run_command", Arguments: json.RawMessage(`{"argv":["cloudflared"]}`)},
				{ID: "managed", Name: "process_start", Arguments: json.RawMessage(`{"request_id":"model-process","argv":["cloudflared"],"keep":true}`)},
			}}, nil
		}
		once.Do(func() { close(started) })
		select {
		case <-release:
			return provider.Turn{Text: "parent done"}, nil
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	})
	input := request(t)
	input.AllowExec, input.MaxTasks, input.TaskTurns = true, 1, 2
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("parent did not reach the model boundary")
	}
	t.Setenv("PATH", t.TempDir())
	child, err := engine.Delegate(t.Context(), parent.ID, core.TaskRequest{RequestID: "child", Prompt: "child",
		Mode: "work", AllowExec: true, MaxTurns: 2, MaxTokens: 64, Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	assertPathCommand(t, engine, child, base, "parent-path")
	var modelProcess *processes.Record
	for _, record := range engine.Processes.List() {
		if record.Owner.RunID == string(child.ID) {
			modelProcess = &record
		}
	}
	if modelProcess == nil || modelProcess.ExecutionPath == nil || *modelProcess.ExecutionPath != base ||
		modelProcess.Owner.ExecutionPath == nil || *modelProcess.Owner.ExecutionPath != base {
		t.Fatalf("model process did not inherit the child's environment: %+v", modelProcess)
	}
	if final := finishedProcess(t, engine, modelProcess.ID); final.ExitCode == nil || *final.ExitCode != 0 {
		t.Fatalf("model process could not launch: %+v", final)
	}
	record, err := engine.StartProcess(t.Context(), parent.ID,
		processes.Start{RequestID: "managed", Argv: []string{"cloudflared"}, Timeout: 5})
	if err != nil {
		t.Fatal(err)
	}
	finishedProcess(t, engine, record.ID)
	view, _, err := engine.Processes.Snapshot(record.ID, 0)
	if err != nil || record.ExecutionPath == nil || *record.ExecutionPath != base ||
		record.Owner.ExecutionPath == nil || *record.Owner.ExecutionPath != base {
		t.Fatalf("managed process lost parent environment: %+v %v", record, err)
	}
	var output strings.Builder
	for _, event := range view.Events {
		output.Write(event.Data)
	}
	if output.String() != "parent-path" {
		t.Fatalf("managed command used another path: %q", output.String())
	}
	close(release)
	completed(t, engine, parent.ID)
}

func TestOwnerShellReceivesItsOwnPathWithoutChangingShellSelection(t *testing.T) {
	engine, _ := shellEngine(t)
	workspace, base := t.TempDir(), t.TempDir()
	pathCommand(t, base, "cloudflared", "shell-path")
	pathCommand(t, filepath.Join(workspace, "node_modules", ".bin"), "wrangler", "project-path")
	t.Setenv("PATH", t.TempDir())
	input := core.ShellRequest{RequestID: "shell-path", Workspace: workspace,
		Command: "cloudflared; wrangler", ExecutionPath: &base}
	record, err := engine.StartShell(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	finishedProcess(t, engine, record.ID)
	view, _, err := engine.Processes.Snapshot(record.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	for _, event := range view.Events {
		output.Write(event.Data)
	}
	if output.String() != "shell-pathproject-path" || record.Request.Argv[0] != "/bin/sh" ||
		record.Request.Argv[1] != "-c" || record.ExecutionPath == nil || *record.ExecutionPath != base {
		t.Fatalf("shell invocation changed or lost PATH: %+v %q", record, output.String())
	}
	before := os.Getenv("PATH")
	again, err := engine.StartShell(t.Context(), input)
	if err != nil || again.ID != record.ID || os.Getenv("PATH") != before {
		t.Fatalf("shell retry changed identity or runtime environment: %+v %v", again, err)
	}
}
