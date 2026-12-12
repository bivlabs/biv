package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/routes"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/goals/progress"
	"github.com/bivlabs/biv/core/internal/provider"
)

const DefaultGraphReads = 3

func (e *Engine) prepareGraphEvidence(ctx context.Context, input GraphRequest, requests []Request) ([]*Event, error) {
	var writes []string
	var broad, planned bool
	for _, node := range input.Nodes {
		writes = append(writes, node.Task.WriteScope...)
		broad = broad || node.Task.AllowExec || node.Task.AllowWrite && node.Task.WriteScope == nil || node.Task.AllowDelegate
	}
	taken := make(map[string]*Event)
	preferred := append(slices.Clone(input.EvidenceInputs), writes...)
	results := make([]*Event, len(requests))
	for i := range requests {
		request := &requests[i]
		if request.Evidence == nil {
			continue
		}
		if request.Evidence.GraphPlan != nil {
			scope, err := evidence.Resolve(*request.Evidence, input.EvidenceInputs, writes, broad)
			if err != nil {
				return nil, fmt.Errorf("%w: node %s evidence: %w", ErrInvalid, input.Nodes[i].Task.RequestID, err)
			}
			request.Evidence = &scope
			anchor, err := e.goalEvidenceAnchorLocked(request)
			if err != nil {
				return nil, err
			}
			planned = true
			if anchor != nil {
				results[i] = anchor
				continue
			}
		}
		key, err := json.Marshal(struct {
			Workspace string         `json:"workspace"`
			Scope     evidence.Scope `json:"scope"`
		}{request.Workspace, *request.Evidence})
		if err != nil {
			return nil, err
		}
		observation, ok := taken[string(key)]
		if !ok {
			captured, err := evidence.CaptureStored(ctx, request.Workspace, *request.Evidence, true,
				filepath.Join(e.config.Directory, "evidence-manifests"), preferred...)
			if err != nil {
				return nil, fmt.Errorf("capture graph baseline for %s: %w", input.Nodes[i].Task.RequestID, err)
			}
			if !captured.Complete {
				return nil, incompleteGraphBaseline(input.Nodes[i].Task.RequestID, captured)
			}
			observation = &Event{Workspace: &captured}
			taken[string(key)] = observation
		}
		results[i] = observation
	}
	if len(input.EvidenceInputs) > 0 && !planned {
		return nil, fmt.Errorf("%w: evidence_inputs require graph_plan", ErrInvalid)
	}
	return results, nil
}

func (e *Engine) graphReadsFullLocked(id RunID) bool {
	run, _ := e.runs[id].journal.state()
	if run.Request.Goal == nil || run.Request.AllowWrite || run.Request.AllowExec {
		return false
	}
	limit := DefaultGraphReads
	if journal, ok := e.goals[run.Request.Goal.ID]; ok && journal.goal.Limits.GraphReads > 0 {
		limit = journal.goal.Limits.GraphReads
	}
	running := 0
	for _, graph := range e.graphs {
		for _, node := range graph.nodes {
			if node.State != GraphRunning || node.RunID == id {
				continue
			}
			other, _ := e.runs[node.RunID].journal.state()
			if other.State == Running && taskRoot(other) == taskRoot(run) &&
				!other.Request.AllowWrite && !other.Request.AllowExec {
				running++
			}
		}
	}
	return running >= limit
}

func bindReadyTask(e *Engine, active *activeRun, resolved Request, pin *routes.FablePin) (Request, error) {
	var backend provider.Backend
	if pin != nil {
		backend = pin
	} else {
		var err error
		backend, err = e.routes.Backend(e.ctx, resolved.Provider, resolved.Auth)
		if err != nil {
			return Request{}, err
		}
	}
	ctx := routes.WithRoute(e.ctx, resolved.Provider, resolved.Auth, backend)
	resolved, release, err := e.acquireAuth(ctx, resolved)
	if err != nil {
		return Request{}, err
	}
	active.journal.mu.Lock()
	active.ctx = routes.WithRoute(active.ctx, resolved.Provider, resolved.Auth, backend)
	active.journal.mu.Unlock()
	active.releaseCredential()
	active.releaseAuth = release
	return resolved, nil
}

func (e *Engine) graphGateLocked(graph *graphRun, node *GraphNodeView) (bool, error) {
	active := e.runs[node.RunID]
	run, _ := active.journal.state()
	if run.Request.ModelSlot == "" {
		return true, nil
	}
	resolved, pin, err := readyTaskRoute(e, run.ParentRunID, run.TaskRequest, run.Request)
	var stop *PlanLimitStopError
	var unavailable *SlotUnavailableError
	if errors.As(err, &stop) || errors.As(err, &unavailable) {
		if graph.held == nil {
			graph.held = make(map[string]time.Duration)
		}
		if _, held := graph.held[node.ID]; !held {
			deadline, _ := active.ctx.Deadline()
			graph.held[node.ID] = time.Until(deadline)
			ctx, cancel := context.WithCancel(e.runs[run.ParentRunID].ctx)
			e.swapRunContextLocked(active, ctx, cancel)
		}
		if stop != nil {
			wait := progress.PlanResetWait(stop.Until, e.now())
			if graph.timer != nil {
				graph.timer.Stop()
			}
			graph.timer = time.NewTimer(wait)
		}
		if node.Reason != err.Error() {
			node.Reason, node.PlanWait, node.SlotWait = err.Error(), nil, nil
			if stop != nil {
				node.PlanWait = stop.Wait()
			} else {
				node.SlotWait = unavailable.Unavailable()
			}
			if err := e.recordGraphNodeLocked(graph, *node); err != nil {
				return false, err
			}
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	changed := false
	if remaining, held := graph.held[node.ID]; held {
		delete(graph.held, node.ID)
		ctx, cancel := context.WithTimeout(e.runs[run.ParentRunID].ctx, max(remaining, 0))
		e.swapRunContextLocked(active, ctx, cancel)
		deadline, _ := ctx.Deadline()
		deadline = deadline.UTC()
		run.DeadlineAt, changed = &deadline, true
	}
	if pin != nil || resolved.Provider != run.Request.Provider || resolved.Auth != run.Request.Auth ||
		resolved.Model != run.Request.Model || resolved.Reasoning != run.Request.Reasoning {
		resolved, err = bindReadyTask(e, active, resolved, pin)
		if err != nil {
			return false, err
		}
		run.Request, changed = resolved, true
	}
	if changed {
		if err := active.journal.append(Event{Kind: "state", Run: &run}); err != nil {
			return false, err
		}
	}
	node.Reason, node.PlanWait, node.SlotWait = "", nil, nil
	return true, nil
}

func (e *Engine) swapRunContextLocked(active *activeRun, ctx context.Context, cancel context.CancelFunc) {
	previous := active.cancel
	active.journal.mu.Lock()
	active.ctx, active.cancel = ctx, cancel
	active.journal.mu.Unlock()
	previous()
}
