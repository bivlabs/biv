package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func graphNode(id string, after ...string) core.GraphNode {
	return core.GraphNode{Task: core.TaskRequest{RequestID: id, Prompt: id,
		MaxTurns: 2, MaxTokens: 64, Timeout: 10}, After: after}
}

func graphTerminal(t *testing.T, engine *core.Engine, receipt core.Event) core.GraphView {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		_, _, changed, err := engine.Snapshot(receipt.RunID, 0)
		if err != nil {
			t.Fatal(err)
		}
		view, err := engine.Graph(ctx, receipt.RunID, receipt.Graph.ID)
		if err != nil {
			t.Fatal(err)
		}
		if view.State != core.GraphRunning && view.State != core.GraphWaiting {
			return view
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("graph did not settle: %+v", view)
		}
	}
}

func graphStarted(t *testing.T, started <-chan string) string {
	t.Helper()
	select {
	case name := <-started:
		return name
	case <-time.After(5 * time.Second):
		t.Fatal("graph node never started")
		return ""
	}
}

func TestGraphChainToolWaitsAndAdoptsAttributedTerminalResults(t *testing.T) {
	input := request(t)
	input.Prompt, input.MaxTurns, input.MaxTasks, input.TaskTurns = "parent", 3, 2, 4
	graph := core.GraphRequest{RequestID: "chain", Nodes: []core.GraphNode{graphNode("a"), graphNode("b", "a")}}
	body, err := json.Marshal(graph)
	if err != nil {
		t.Fatal(err)
	}
	var parents, successors atomic.Int32
	parentWaiting := make(chan struct{})
	var engine *core.Engine
	engine = budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		switch in.Messages[0].Content {
		case "parent":
			switch parents.Add(1) {
			case 1:
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "graph", Name: "task_graph", Arguments: body}}}, nil
			case 2:
				close(parentWaiting)
				return provider.Turn{Text: "waiting"}, nil
			default:
				adopted := make(map[string]bool)
				for _, message := range in.Messages {
					at := strings.IndexByte(message.Content, '\n')
					if at < 0 {
						continue
					}
					var result core.TaskResult
					if json.Unmarshal([]byte(message.Content[at+1:]), &result) == nil && result.GraphNode != nil {
						if result.Run.State != core.Completed || result.GraphNode.State != core.GraphCompleted {
							return provider.Turn{}, errors.New("parent adopted a false success")
						}
						adopted[result.GraphNode.ID] = true
					}
				}
				if !adopted["a"] || !adopted["b"] {
					return provider.Turn{}, errors.New("parent settled before graph adoption")
				}
				return provider.Turn{Text: "assembled"}, nil
			}
		case "a":
			select {
			case <-parentWaiting:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
			return provider.Turn{Text: "source-output"}, nil
		case "b":
			if successors.Add(1) == 1 {
				for _, message := range in.Messages {
					at := strings.LastIndexByte(message.Content, '\n')
					if at < 0 {
						continue
					}
					var dependency core.GraphDependency
					if json.Unmarshal([]byte(message.Content[at+1:]), &dependency) != nil || dependency.NodeID != "a" {
						continue
					}
					run, _, _, err := engine.Snapshot(dependency.RunID, 0)
					if err != nil || run.State != core.Completed || dependency.Sequence != run.Sequence {
						return provider.Turn{}, errors.New("successor started before durable prerequisite completion")
					}
					args, err := json.Marshal(struct {
						ID core.RunID `json:"id"`
					}{dependency.RunID})
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "source", Name: "task_status", Arguments: args}}}, err
				}
				return provider.Turn{}, errors.New("dependency attribution missing")
			}
			var result core.TaskResult
			last := in.Messages[len(in.Messages)-1]
			if last.IsError || json.Unmarshal([]byte(last.Content), &result) != nil || result.Output != "source-output" {
				return provider.Turn{}, errors.New("successor cannot access prerequisite output")
			}
			return provider.Turn{Text: "successor-output"}, nil
		}
		return provider.Turn{}, errors.New("unexpected model input")
	}})
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if final := completed(t, engine, parent.ID); final.State != core.Completed || parents.Load() != 3 || successors.Load() != 2 {
		t.Fatalf("graph did not complete through model tools and parent adoption: %+v calls=%d/%d", final, parents.Load(), successors.Load())
	}
	event := runEvent(t, engine, parent.ID, func(e core.Event) bool { return e.Kind == "graph_submitted" })
	view := graphTerminal(t, engine, event)
	if view.State != core.GraphCompleted {
		t.Fatal(view)
	}
	_, events, _, err := engine.Snapshot(parent.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	adopted := make(map[core.RunID]int)
	for _, event := range events {
		if event.TaskResult != nil && event.Kind == "task_result" {
			adopted[event.TaskResult.Run.ID]++
		}
	}
	for _, node := range view.Nodes {
		if adopted[node.RunID] != 1 {
			t.Fatalf("terminal result not adopted exactly once: %v", adopted)
		}
	}
}

func TestGraphDiamondRunsIndependentReadsBeforeJoining(t *testing.T) {
	started := make(chan string, 4)
	release := map[string]chan struct{}{"a": make(chan struct{}), "b": make(chan struct{}), "c": make(chan struct{})}
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		name := in.Messages[0].Content
		if name == "work" {
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		started <- name
		if gate := release[name]; gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		}
		return provider.Turn{Text: name + "-done"}, nil
	}}, core.ModelConcurrency{Total: 3, PerWorkspace: 3, PerAuthRoute: 3})
	input := request(t)
	input.MaxTasks, input.TaskTurns = 4, 8
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := engine.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{RequestID: "diamond",
		Nodes: []core.GraphNode{graphNode("d", "b", "c"), graphNode("b", "a"), graphNode("c", "a"), graphNode("a")}})
	if err != nil || receipt.Graph == nil {
		t.Fatal(err)
	}
	if got := graphStarted(t, started); got != "a" {
		t.Fatalf("prerequisite bypassed: %s", got)
	}
	close(release["a"])
	branches := map[string]bool{graphStarted(t, started): true, graphStarted(t, started): true}
	if !branches["b"] || !branches["c"] {
		t.Fatalf("independent reads were serialized: %v", branches)
	}
	view, err := engine.Graph(t.Context(), parent.ID, receipt.Graph.ID)
	if err != nil || view.Nodes[0].State != core.GraphWaiting {
		t.Fatalf("join started early: %+v %v", view, err)
	}
	close(release["b"])
	if final := completed(t, engine, view.Nodes[1].RunID); final.State != core.Completed {
		t.Fatal(final)
	}
	view, err = engine.Graph(t.Context(), parent.ID, receipt.Graph.ID)
	if err != nil || view.Nodes[0].State != core.GraphWaiting {
		t.Fatalf("join skipped second prerequisite: %+v %v", view, err)
	}
	close(release["c"])
	if got := graphStarted(t, started); got != "d" {
		t.Fatal(got)
	}
	if view := graphTerminal(t, engine, receipt); view.State != core.GraphCompleted {
		t.Fatal(view)
	}
}
