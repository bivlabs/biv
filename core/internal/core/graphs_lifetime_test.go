package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/skills"
)

func TestGraphDeadlineIncludesQueuedTime(t *testing.T) {
	started := make(chan string, 2)
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content != "work" {
			started <- in.Messages[0].Content
		}
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}})
	input := request(t)
	input.MaxTasks, input.TaskTurns, input.Timeout = 2, 4, 1
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	a, b := graphNode("a"), graphNode("b", "a")
	a.Task.Timeout, b.Task.Timeout = 1, 1
	receipt, err := engine.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{RequestID: "deadline", Nodes: []core.GraphNode{a, b}})
	if err != nil {
		t.Fatal(err)
	}
	if got := graphStarted(t, started); got != "a" {
		t.Fatal(got)
	}
	for _, node := range receipt.Graph.Nodes {
		run, _, _, err := engine.Snapshot(node.RunID, 0)
		if err != nil || run.DeadlineAt == nil || !run.DeadlineAt.Equal(*parent.DeadlineAt) {
			t.Fatalf("node did not reserve its admission deadline: %+v %v", run, err)
		}
	}
	view := graphTerminal(t, engine, receipt)
	if view.State != core.GraphFailed || view.Nodes[0].State != core.GraphFailed ||
		view.Nodes[1].State != core.GraphFailed && view.Nodes[1].State != core.GraphBlocked {
		t.Fatalf("deadline became success or waiting: %+v", view)
	}
	select {
	case name := <-started:
		t.Fatalf("queued deadline node executed: %s", name)
	default:
	}
}

func TestGraphDelegationClearsForkAndKeepsSelectedSkillsAndApprovalPolicy(t *testing.T) {
	input := request(t)
	input.Prompt = "source"
	var children atomic.Int32
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[len(in.Messages)-1].Content == "work" {
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		if in.Messages[0].Content == "child" && children.Add(1) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file",
				Arguments: json.RawMessage(`{"path":"marker","content":"must-be-approved"}`)}}}, nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	source := submitForkRun(t, engine, input)
	directory := filepath.Join(input.Workspace, ".agents", "skills", "graph-skill")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte("---\nname: graph-skill\n---\nInspect assigned work."), 0600); err != nil {
		t.Fatal(err)
	}
	allowFolderSkills(t, engine, input.Workspace)
	doc, err := engine.Skills.Get(t.Context(), input.Workspace, "workspace", "graph-skill")
	if err != nil {
		t.Fatal(err)
	}
	input.Skills = []skills.Ref{{Scope: doc.Scope, ID: doc.ID, SHA256: doc.SHA256}}
	input.RequestID, input.Prompt, input.ApprovalPolicy = "owner", "work", "ask"
	input.Fork = &core.ForkReference{RunID: source.ID, Sequence: source.Sequence}
	input.AllowWrite, input.MaxTasks, input.TaskTurns = true, 1, 2
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	child := graphNode("child")
	child.Task.Mode, child.Task.AllowWrite = "work", true
	receipt, err := engine.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{RequestID: "inherited", Nodes: []core.GraphNode{child}})
	if err != nil {
		t.Fatal(err)
	}
	id := receipt.Graph.Nodes[0].RunID
	event := runEvent(t, engine, id, func(e core.Event) bool { return e.Approval != nil })
	run, _, _, err := engine.Snapshot(id, 0)
	if err != nil || run.Request.Fork != nil || run.Request.ApprovalPolicy != "ask" ||
		!reflect.DeepEqual(run.Request.Skills, input.Skills) || run.Request.Provider != input.Provider ||
		run.Request.Auth != input.Auth || run.Request.Model != input.Model {
		t.Fatalf("delegation lost inheritance or retained fork replay: %+v %v", run.Request, err)
	}
	if _, err := os.Stat(filepath.Join(input.Workspace, "marker")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("graph child executed without approval", err)
	}
	if _, err := engine.DecideApproval(t.Context(), id, approvalInput(event, "deny")); err != nil {
		t.Fatal(err)
	}
	if view := graphTerminal(t, engine, receipt); view.State != core.GraphCompleted || children.Load() != 2 {
		t.Fatal(view)
	}
}

func TestGraphCancelCleansUpActiveChildProcesses(t *testing.T) {
	var children atomic.Int32
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		if in.Messages[0].Content == "a" && children.Add(1) == 1 {
			return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "process", Name: "process_start",
				Arguments: json.RawMessage(`{"request_id":"cat","argv":["/bin/cat"],"timeout_seconds":10}`)}}}, nil
		}
		<-ctx.Done()
		return provider.Turn{}, ctx.Err()
	}})
	input := request(t)
	input.AllowExec, input.MaxTasks, input.TaskTurns = true, 2, 4
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	a := graphNode("a")
	a.Task.Mode, a.Task.AllowExec = "work", true
	receipt, err := engine.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{
		RequestID: "process", Nodes: []core.GraphNode{a, graphNode("b", "a")}})
	if err != nil {
		t.Fatal(err)
	}
	event := runEvent(t, engine, receipt.Graph.Nodes[0].RunID, func(e core.Event) bool {
		return e.Message != nil && e.Message.ToolCallID == "process"
	})
	var process processes.Record
	if event.Message.IsError || json.Unmarshal([]byte(event.Message.Content), &process) != nil {
		t.Fatal("process did not start", event.Message)
	}
	_, changed, err := engine.Processes.Snapshot(process.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.CancelGraph(t.Context(), parent.ID, receipt.Graph.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		view, next, err := engine.Processes.Snapshot(process.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if view.Process.State != processes.Running {
			if view.Process.State != processes.Cancelled {
				t.Fatal(view.Process)
			}
			break
		}
		select {
		case <-changed:
			changed = next
		case <-ctx.Done():
			t.Fatal("graph process survived cancellation")
		}
	}
	if view := graphTerminal(t, engine, receipt); view.State != core.GraphCancelled {
		t.Fatal(view)
	}
}
