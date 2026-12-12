package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGraphReservationsMixWithDirectAndTeamAndConcurrentRetries(t *testing.T) {
	for _, limits := range []struct {
		name         string
		tasks, turns int
	}{{"count", 4, 32}, {"turns", 8, 8}} {
		t.Run(limits.name, func(t *testing.T) {
			var calls atomic.Int32
			engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
				if in.Messages[0].Content == "work" {
					<-ctx.Done()
					return provider.Turn{}, ctx.Err()
				}
				calls.Add(1)
				return provider.Turn{Text: "done"}, nil
			}})
			input := request(t)
			input.MaxTasks, input.TaskTurns = limits.tasks, limits.turns
			parent, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			direct, err := engine.Delegate(t.Context(), parent.ID, graphNode("a").Task)
			if err != nil {
				t.Fatal(err)
			}
			team, err := engine.DelegateTeam(t.Context(), parent.ID, core.TeamRequest{
				RequestID: "team", Tasks: []core.TaskRequest{graphNode("b").Task}})
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []core.RunID{direct.ID, team.Members[0].ID} {
				if final := completed(t, engine, id); final.State != core.Completed {
					t.Fatal(final)
				}
			}
			graph := core.GraphRequest{RequestID: "graph", Nodes: []core.GraphNode{graphNode("a"), graphNode("b", "a")}}
			type outcome struct {
				event core.Event
				err   error
			}
			results := make(chan outcome, 8)
			start := make(chan struct{})
			for range cap(results) {
				go func() {
					<-start
					event, err := engine.SubmitGraph(t.Context(), parent.ID, graph)
					results <- outcome{event, err}
				}()
			}
			close(start)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var receipt core.Event
			var original []byte
			for range cap(results) {
				var result outcome
				select {
				case result = <-results:
				case <-ctx.Done():
					t.Fatal("concurrent graph admission did not return")
				}
				if result.err != nil {
					t.Fatal(result.err)
				}
				data, err := json.Marshal(result.event)
				if err != nil {
					t.Fatal(err)
				}
				if original == nil {
					original, receipt = data, result.event
				} else if !bytes.Equal(original, data) {
					t.Fatal("graph retry returned advancing state instead of original receipt")
				}
			}
			view := graphTerminal(t, engine, receipt)
			if view.State != core.GraphCompleted || calls.Load() != 4 {
				t.Fatalf("graph retry duplicated execution: %+v calls=%d", view, calls.Load())
			}
			if view.Nodes[0].RunID == direct.ID || view.Nodes[1].RunID == team.Members[0].ID ||
				view.Nodes[0].TaskRequestID == "a" || view.Nodes[1].TaskRequestID == "b" {
				t.Fatal("graph IDs collided with ordinary tasks")
			}
			list, err := engine.Tasks(parent.ID)
			if err != nil || list.ReservedTasks != 4 || list.ReservedTurns != 8 {
				t.Fatalf("mixed reservation accounting failed: %+v %v", list, err)
			}
			if _, err := engine.Delegate(t.Context(), parent.ID, graphNode("extra").Task); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("direct work bypassed graph reservation: %v", err)
			}
			if _, err := engine.DelegateTeam(t.Context(), parent.ID, core.TeamRequest{
				RequestID: "extra", Tasks: []core.TaskRequest{graphNode("extra").Task}}); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("team bypassed graph reservation: %v", err)
			}
			graph.RequestID = "extra"
			if _, err := engine.SubmitGraph(t.Context(), parent.ID, graph); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("graph bypassed existing reservations: %v", err)
			}
			graph.RequestID = "graph"
			graph.Nodes[0].Task.Prompt = "changed"
			if _, err := engine.SubmitGraph(t.Context(), parent.ID, graph); !errors.Is(err, core.ErrConflict) {
				t.Fatalf("graph ID reuse accepted new payload: %v", err)
			}
		})
	}
}
