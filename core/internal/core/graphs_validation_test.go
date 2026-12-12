package core_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGraphRejectsInvalidStructureBeforeReservingOrStartingChildren(t *testing.T) {
	for _, tc := range []struct {
		name  string
		nodes []core.GraphNode
	}{
		{"empty", nil},
		{"cycle", []core.GraphNode{graphNode("a", "b"), graphNode("b", "a")}},
		{"unknown", []core.GraphNode{graphNode("a", "missing")}},
		{"duplicate node", []core.GraphNode{graphNode("a"), graphNode("a")}},
		{"duplicate dependency", []core.GraphNode{graphNode("a"), graphNode("b", "a", "a")}},
		{"self", []core.GraphNode{graphNode("a", "a")}},
		{"invalid ID", []core.GraphNode{graphNode("a:b")}},
		{"too many", make([]core.GraphNode, 17)},
		{"prompt budget", []core.GraphNode{
			{Task: core.TaskRequest{RequestID: "a", Prompt: strings.Repeat("a", (1<<19)+1), MaxTurns: 1, MaxTokens: 64, Timeout: 10}},
			{Task: core.TaskRequest{RequestID: "b", Prompt: strings.Repeat("b", 1<<19), MaxTurns: 1, MaxTokens: 64, Timeout: 10}},
		}},
		{"grant escalation", []core.GraphNode{
			graphNode("a"), {Task: core.TaskRequest{RequestID: "b", Prompt: "b", Mode: "work", AllowWrite: true, MaxTurns: 1, MaxTokens: 64, Timeout: 10}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var childCalls atomic.Int32
			engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
				if in.Messages[0].Content != "work" {
					childCalls.Add(1)
					return provider.Turn{Text: "unexpected"}, nil
				}
				<-ctx.Done()
				return provider.Turn{}, ctx.Err()
			}})
			input := request(t)
			input.MaxTasks, input.TaskTurns = 16, 32
			parent, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := engine.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{RequestID: "invalid", Nodes: tc.nodes}); !errors.Is(err, core.ErrInvalid) {
				t.Fatalf("invalid graph accepted: %v", err)
			}
			list, err := engine.Tasks(parent.ID)
			if err != nil || list.ReservedTasks != 0 || list.ReservedTurns != 0 || len(engine.List()) != 1 || childCalls.Load() != 0 {
				t.Fatalf("preflight rejection leaked work: %+v %v calls=%d", list, err, childCalls.Load())
			}
		})
	}
}

func TestGraphFailedPrerequisiteBlocksTransitivelyButIndependentReadCompletes(t *testing.T) {
	var blockedCalls atomic.Int32
	engine := budgetEngine(t, backend{func(ctx context.Context, in provider.Input) (provider.Turn, error) {
		switch in.Messages[0].Content {
		case "work":
			<-ctx.Done()
			return provider.Turn{}, ctx.Err()
		case "a":
			return provider.Turn{}, errors.New("local prerequisite failure")
		case "b", "c":
			blockedCalls.Add(1)
		}
		return provider.Turn{Text: "independent-output"}, nil
	}})
	input := request(t)
	input.MaxTasks, input.TaskTurns = 4, 8
	parent, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := engine.SubmitGraph(t.Context(), parent.ID, core.GraphRequest{RequestID: "failure",
		Nodes: []core.GraphNode{graphNode("c", "b"), graphNode("b", "a"), graphNode("a"), graphNode("independent")}})
	if err != nil {
		t.Fatal(err)
	}
	view := graphTerminal(t, engine, receipt)
	if view.State != core.GraphFailed || view.Nodes[0].State != core.GraphBlocked ||
		view.Nodes[1].State != core.GraphBlocked || view.Nodes[2].State != core.GraphFailed ||
		view.Nodes[3].State != core.GraphCompleted || blockedCalls.Load() != 0 {
		t.Fatalf("incorrect failure propagation: %+v calls=%d", view, blockedCalls.Load())
	}
	for _, node := range view.Nodes[:2] {
		result, err := engine.TaskStatus(t.Context(), parent.ID, node.RunID, false)
		if err != nil || result.Run.State != core.Failed || result.Run.Error == "" ||
			result.GraphNode == nil || result.GraphNode.State != core.GraphBlocked || node.Sequence == 0 {
			t.Fatalf("blocked terminal evidence missing: %+v %v", result, err)
		}
		_, events, _, err := engine.Snapshot(node.RunID, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.Kind == "model_request" || event.Kind == "tool_started" {
				t.Fatal("blocked node executed")
			}
		}
	}
}
