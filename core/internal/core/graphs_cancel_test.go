package core_test

import (
	"context"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGraphCancellationSettlesQueuedNodesWithoutCancellingUnrelatedWork(t *testing.T) {
	for _, scope := range []string{"graph", "node", "parent"} {
		t.Run(scope, func(t *testing.T) {
			started := make(chan string, 2)
			engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
				if in.Messages[0].Content == "a" || in.Messages[0].Content == "b" {
					started <- in.Messages[0].Content
				}
				<-ctx.Done()
				return provider.Turn{}, ctx.Err()
			}}, core.ModelConcurrency{Total: 3, PerWorkspace: 3, PerAuthRoute: 3})
			input := request(t)
			input.MaxTasks, input.TaskTurns = 3, 6
			parent, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			unrelated, err := engine.Delegate(t.Context(), parent.ID, graphNode("unrelated").Task)
			if err != nil {
				t.Fatal(err)
			}
			caller, disconnect := context.WithCancel(t.Context())
			receipt, err := engine.SubmitGraph(caller, parent.ID, core.GraphRequest{
				RequestID: "cancel", Nodes: []core.GraphNode{graphNode("a"), graphNode("b", "a")}})
			if err != nil {
				t.Fatal(err)
			}
			disconnect()
			if got := graphStarted(t, started); got != "a" {
				t.Fatal(got)
			}
			view, err := engine.Graph(t.Context(), parent.ID, receipt.Graph.ID)
			if err != nil || view.Nodes[0].State != core.GraphRunning || view.Nodes[1].State != core.GraphWaiting {
				t.Fatalf("disconnect changed core-owned lifetime: %+v %v", view, err)
			}
			switch scope {
			case "graph":
				_, err = engine.CancelGraph(t.Context(), parent.ID, view.ID)
			case "node":
				err = engine.CancelTask(t.Context(), parent.ID, view.Nodes[0].RunID)
			case "parent":
				err = engine.Cancel(parent.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			view = graphTerminal(t, engine, receipt)
			want := core.GraphCancelled
			if scope == "node" {
				want = core.GraphBlocked
			}
			if view.Nodes[0].State != core.GraphCancelled || view.Nodes[1].State != want ||
				view.State == core.GraphCompleted {
				t.Fatalf("cancellation produced false success: %+v", view)
			}
			select {
			case name := <-started:
				t.Fatalf("queued node started: %s", name)
			default:
			}
			parentState, _, _, err := engine.Snapshot(parent.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			if scope == "parent" {
				if final := completed(t, engine, unrelated.ID); final.State != core.Cancelled {
					t.Fatal(final)
				}
			} else {
				other, _, _, err := engine.Snapshot(unrelated.ID, 0)
				if err != nil || parentState.State != core.Running || other.State != core.Running {
					t.Fatalf("graph cancellation escaped its subtree: %+v %+v %v", parentState, other, err)
				}
			}
		})
	}
}
