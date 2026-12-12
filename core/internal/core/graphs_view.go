package core

import (
	"context"
	"fmt"
	"sort"
)

func (e *Engine) Graph(ctx context.Context, parentID RunID, graphID string) (GraphView, error) {
	if err := ctx.Err(); err != nil {
		return GraphView{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.quarantinedRunLocked(parentID) {
		return GraphView{}, ErrQuarantined
	}
	if parent := e.runs[parentID]; parent != nil {
		run, _ := parent.journal.state()
		if err := e.checkWorkspaceAvailableLocked(run.Request.Workspace); err != nil {
			return GraphView{}, err
		}
	}
	graph, ok := e.graphs[graphID]
	if !ok || graph.receipt.Graph.ParentRunID != parentID {
		return GraphView{}, ErrNotFound
	}
	return e.graphViewLocked(graph), nil
}

func (e *Engine) Graphs(parentID RunID) ([]GraphView, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	parent, ok := e.runs[parentID]
	if !ok {
		if e.quarantinedRunLocked(parentID) {
			return nil, ErrQuarantined
		}
		return nil, ErrNotFound
	}
	run, _ := parent.journal.state()
	if err := e.checkWorkspaceAvailableLocked(run.Request.Workspace); err != nil {
		return nil, err
	}
	views := make([]GraphView, 0)
	for _, graph := range e.graphs {
		if graph.receipt.Graph.ParentRunID == parentID {
			views = append(views, e.graphViewLocked(graph))
		}
	}
	sort.Slice(views, func(i, j int) bool { return views[i].ID < views[j].ID })
	return views, nil
}

func (e *Engine) graphViewLocked(graph *graphRun) GraphView {
	view := *graph.receipt.Graph
	view.Request = cloneGraphRequest(view.Request)
	view.Nodes = append([]GraphNodeView(nil), graph.nodes...)
	view.CancelRequested = graph.cancel
	view.State = GraphCompleted
	waiting, running := false, false
	for i := range view.Nodes {
		node := &view.Nodes[i]
		node.After = append([]string(nil), node.After...)
		j := e.runs[node.RunID].journal
		j.mu.Lock()
		run, terminal := j.run, j.index.terminalSequence
		j.mu.Unlock()
		if run.State != Running && node.State != GraphBlocked {
			node.State, node.Reason, node.PlanWait, node.SlotWait = GraphState(run.State), run.Error, nil, nil
		}
		if run.State != Running && terminal != 0 {
			node.Sequence = terminal
		}
		switch node.State {
		case GraphWaiting:
			waiting = true
		case GraphRunning:
			running = true
		case GraphFailed, GraphBlocked:
			view.State = GraphFailed
		case GraphInterrupted:
			if view.State != GraphFailed {
				view.State = GraphInterrupted
			}
		case GraphCancelled:
			if view.State == GraphCompleted {
				view.State = GraphCancelled
			}
		}
	}
	if running {
		view.State = GraphRunning
	} else if waiting {
		view.State = GraphWaiting
	}
	return view
}

func (e *Engine) CancelGraph(ctx context.Context, parentID RunID, graphID string) (GraphView, error) {
	if err := ctx.Err(); err != nil {
		return GraphView{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return GraphView{}, ErrClosed
	}
	if e.quarantinedRunLocked(parentID) {
		return GraphView{}, ErrQuarantined
	}
	if parent := e.runs[parentID]; parent != nil {
		run, _ := parent.journal.state()
		if err := e.checkWorkspaceAvailableLocked(run.Request.Workspace); err != nil {
			return GraphView{}, err
		}
	}
	graph, ok := e.graphs[graphID]
	if !ok || graph.receipt.Graph.ParentRunID != parentID {
		return GraphView{}, ErrNotFound
	}
	view := e.graphViewLocked(graph)
	if graph.cancel || view.State != GraphRunning && view.State != GraphWaiting {
		return view, nil
	}
	progress := GraphProgress{GraphID: graphID, State: GraphCancelled, Reason: "graph cancellation requested"}
	if err := e.runs[parentID].journal.append(Event{Kind: "graph_cancel_requested", GraphProgress: &progress}); err != nil {
		return GraphView{}, err
	}
	graph.cancel = true
	for _, node := range graph.nodes {
		active := e.runs[node.RunID]
		if active.cancel != nil {
			active.cancel()
		}
		e.Processes.CancelRun(string(node.RunID))
		e.cancelChildrenLocked(node.RunID)
	}
	return e.graphViewLocked(graph), nil
}

func (e *Engine) graphWaitingLocked(id RunID) bool {
	for _, graph := range e.graphs {
		for _, node := range graph.nodes {
			if node.RunID == id {
				return node.State == GraphWaiting
			}
		}
	}
	return false
}

func (e *Engine) graphNodeLocked(id RunID) (string, *GraphNodeView) {
	for _, graph := range e.graphs {
		for i, node := range graph.nodes {
			if node.RunID == id {
				view := e.graphViewLocked(graph)
				return view.ID, &view.Nodes[i]
			}
		}
	}
	return "", nil
}

func (e *Engine) recordGraphNodeLocked(graph *graphRun, node GraphNodeView) error {
	progress := GraphProgress{GraphID: graph.receipt.Graph.ID, NodeID: node.ID,
		RunID: node.RunID, State: node.State, Reason: node.Reason, Sequence: node.Sequence, PlanWait: node.PlanWait,
		SlotWait: node.SlotWait}
	if err := e.runs[graph.receipt.Graph.ParentRunID].journal.append(
		Event{Kind: "graph_progress", GraphProgress: &progress}); err != nil {
		return fmt.Errorf("record graph progress: %w", err)
	}
	for i := range graph.nodes {
		if graph.nodes[i].ID == node.ID {
			graph.nodes[i] = node
			break
		}
	}
	return nil
}
