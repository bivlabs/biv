package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
)

func validateGraph(input GraphRequest) error {
	if !safeID.MatchString(input.RequestID) || len(input.Nodes) < 1 || len(input.Nodes) > 16 {
		return fmt.Errorf("%w: graph requires an ID and 1..16 nodes", ErrInvalid)
	}
	nodes := make(map[string]GraphNode)
	bytes := 0
	for _, node := range input.Nodes {
		id := node.Task.RequestID
		if !safeID.MatchString(id) {
			return fmt.Errorf("%w: invalid graph node ID", ErrInvalid)
		}
		if _, exists := nodes[id]; exists {
			return fmt.Errorf("%w: duplicate graph node ID", ErrInvalid)
		}
		nodes[id] = node
		bytes += len(node.Task.Prompt)
	}
	if bytes > 1<<20 {
		return fmt.Errorf("%w: graph prompt total exceeds 1 MiB", ErrInvalid)
	}
	for id, node := range nodes {
		seen := make(map[string]bool)
		for _, dependency := range node.After {
			if _, exists := nodes[dependency]; !exists || dependency == id || seen[dependency] {
				return fmt.Errorf("%w: unknown, self or duplicate graph dependency", ErrInvalid)
			}
			seen[dependency] = true
		}
	}
	done := make(map[string]bool)
	for range len(nodes) {
		for id, node := range nodes {
			ready := true
			for _, dependency := range node.After {
				ready = ready && done[dependency]
			}
			if ready {
				done[id] = true
			}
		}
	}
	if len(done) != len(nodes) {
		return fmt.Errorf("%w: cyclic graph dependencies", ErrInvalid)
	}
	return nil
}

func (e *Engine) SubmitGraph(ctx context.Context, parentID RunID, input GraphRequest) (Event, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	input = cloneGraphRequest(input)
	var slots []string
	for _, node := range input.Nodes {
		slots = append(slots, node.Task.ModelSlot)
	}
	checkChildSlotSignIns(ctx, e, parentID, slots...)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Event{}, ErrClosed
	}
	parentActive, ok := e.runs[parentID]
	if !ok {
		if e.quarantinedRunLocked(parentID) {
			return Event{}, ErrQuarantined
		}
		return Event{}, ErrNotFound
	}
	parent, _ := parentActive.journal.state()
	id := fmt.Sprintf("%x", sha256.Sum256([]byte("biv-core:graph:"+string(parentID)+":"+input.RequestID)))
	if err := validateGraph(input); err != nil {
		return Event{}, e.recordGraphAdmissionFailure(parentActive.journal, id, input, "request", err)
	}
	if err := normalizeGraphScopes(&input); err != nil {
		return Event{}, e.recordGraphAdmissionFailure(parentActive.journal, id, input, "request", err)
	}
	if previous, ok := e.graphs[id]; ok {
		if !reflect.DeepEqual(previous.receipt.Graph.Request, input) {
			return Event{}, e.recordGraphAdmissionFailure(parentActive.journal, id, input, "request", fmt.Errorf("%w: graph request ID reused with different content", ErrConflict))
		}
		return graphReceipt(previous)
	}
	requests := make([]Request, len(input.Nodes))
	origins := make([]taskOrigin, len(input.Nodes))
	for i, node := range input.Nodes {
		origins[i] = taskOrigin{parent: parent, request: node.Task, team: id}
		request, err := e.taskRequestLocked(&origins[i])
		if err != nil {
			return Event{}, e.recordGraphAdmissionFailure(parentActive.journal, id, input, "request", err)
		}
		request.RequestID = fmt.Sprintf("%x", sha256.Sum256([]byte("biv-core:graph-task:"+id+":"+node.Task.RequestID)))
		requests[i] = request
	}
	baselines, err := e.prepareGraphEvidence(ctx, input, requests)
	if err != nil {
		return Event{}, e.recordGraphAdmissionFailure(parentActive.journal, id, input, "evidence", err)
	}
	if err := e.taskReservationsLocked(parent, requests); err != nil {
		return Event{}, e.recordGraphAdmissionFailure(parentActive.journal, id, input, "budget", err)
	}
	view := GraphView{ID: id, ParentRunID: parentID, RootRunID: taskRoot(parent), Request: input, State: GraphWaiting}
	var prepared []*activeRun
	var admissionErr error
	var receipt Event
	for i, request := range requests {
		node := input.Nodes[i]
		task := node.Task
		task.RequestID = "graph:" + id + ":" + task.RequestID
		origins[i].request = task
		active, run, err := e.recordRunLocked(request, 1, &origins[i])
		if err != nil {
			admissionErr = err
			break
		}
		prepared = append(prepared, active)
		view.Nodes = append(view.Nodes, GraphNodeView{ID: node.Task.RequestID, After: node.After,
			TaskRequestID: task.RequestID, RunID: run.ID, State: GraphWaiting})
		if baselines[i] != nil {
			baseline := baselines[i]
			event := Event{Kind: "workspace_baseline", Workspace: baseline.Workspace}
			if baseline.RunID != "" && request.Evidence.GraphPlan != nil {
				event.WorkspaceOrigin = originalBaseline(*baseline)
			}
			active.journal.mu.Lock()
			committed, err := active.journal.appendLocked(event)
			active.journal.mu.Unlock()
			if err != nil {
				admissionErr = err
				break
			}
			if baseline.RunID == "" {
				baseline.RunID, baseline.Sequence = committed.RunID, committed.Sequence
			}
		}
	}
	if admissionErr == nil {
		parentActive.journal.mu.Lock()
		receipt, admissionErr = parentActive.journal.appendLocked(Event{Kind: "graph_submitted", Graph: &view})
		parentActive.journal.mu.Unlock()
	}
	if admissionErr != nil {
		cause := admissionErr
		for _, active := range prepared {
			admissionErr = errors.Join(admissionErr, e.abandonPreparedLocked(active, cause))
		}
		return Event{}, admissionErr
	}
	graph := &graphRun{receipt: receipt, nodes: append([]GraphNodeView(nil), view.Nodes...)}
	e.graphs[id] = graph
	e.workers.Add(1)
	go func() {
		defer e.workers.Done()
		e.executeGraph(graph)
	}()
	return graphReceipt(graph)
}

func graphReceipt(graph *graphRun) (Event, error) {
	data, err := json.Marshal(graph.receipt)
	if err != nil {
		return Event{}, err
	}
	var event Event
	err = json.Unmarshal(data, &event)
	return event, err
}
