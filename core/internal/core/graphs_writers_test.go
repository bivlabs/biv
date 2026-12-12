package core_test

import (
	"context"
	"errors"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGraphWritersSerializeAgainstDirectTasksWhileReadsProceed(t *testing.T) {
	started := make(chan string, 4)
	gates := map[string]chan struct{}{"direct": make(chan struct{}), "a": make(chan struct{}), "b": make(chan struct{})}
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		name := in.Messages[0].Content
		if name == "work" {
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		}
		started <- name
		if gate := gates[name]; gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			}
		}
		return provider.Turn{Text: "done"}, nil
	}}, core.ModelConcurrency{Total: 3, PerWorkspace: 3, PerAuthRoute: 3})
	input := request(t)
	input.AllowWrite, input.MaxTasks, input.TaskTurns = true, 5, 10
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	direct := graphNode("direct").Task
	direct.Mode, direct.AllowWrite = "work", true
	if _, err := engine.Delegate(t.Context(), parent.ID, direct); err != nil {
		t.Fatal(err)
	}
	if got := graphStarted(t, started); got != "direct" {
		t.Fatal(got)
	}
	a, b := graphNode("a"), graphNode("b")
	a.Task.Mode, a.Task.AllowWrite, b.Task.Mode, b.Task.AllowWrite = "work", true, "work", true
	receipt, err := engine.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{
		RequestID: "writers", Nodes: []core.GraphNode{a, b, graphNode("read")}})
	if err != nil {
		t.Fatal(err)
	}
	if got := graphStarted(t, started); got != "read" {
		t.Fatalf("graph writer overlapped direct writer: %s", got)
	}
	view, err := engine.Graph(t.Context(), parent.ID, receipt.Graph.ID)
	if err != nil || view.Nodes[0].State != core.GraphWaiting || view.Nodes[1].State != core.GraphWaiting {
		t.Fatalf("queued writers not exposed as waiting: %+v %v", view, err)
	}
	close(gates["direct"])
	if got := graphStarted(t, started); got != "a" {
		t.Fatalf("wrong first graph writer: %s", got)
	}
	view, err = engine.Graph(t.Context(), parent.ID, receipt.Graph.ID)
	if err != nil || view.Nodes[1].State != core.GraphWaiting {
		t.Fatalf("second writer started concurrently: %+v %v", view, err)
	}
	direct.RequestID = "conflicting-direct"
	if _, err := engine.Delegate(t.Context(), parent.ID, direct); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("direct task bypassed graph writer: %v", err)
	}
	if _, err := engine.DelegateTeam(t.Context(), parent.ID, core.TeamRequest{
		RequestID: "conflicting-team", Tasks: []core.TaskRequest{direct}}); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("team bypassed graph writer: %v", err)
	}
	close(gates["a"])
	if got := graphStarted(t, started); got != "b" {
		t.Fatal(got)
	}
	close(gates["b"])
	if view := graphTerminal(t, engine, receipt); view.State != core.GraphCompleted {
		t.Fatal(view)
	}
}
