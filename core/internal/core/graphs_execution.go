package core

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/routes"
)

func (e *Engine) executeGraph(graph *graphRun) {
	signal := e.routes.SignInSignal()
	for {
		e.mu.Lock()
		cases := []reflect.SelectCase{{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(e.effectChanged)}}
		for _, active := range e.runs {
			run, changed := active.journal.state()
			if taskRoot(run) != graph.receipt.Graph.RootRunID {
				continue
			}
			cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(changed)})
			if active.ctx != nil && active.ctx.Err() == nil {
				cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(active.ctx.Done())})
			}
		}
		for _, process := range e.workspaceProcessesLocked(graph.receipt.Graph.RootRunID) {
			_, changed, err := e.Processes.Status(process.ID)
			if err != nil {
				e.stopGraphLocked(graph, err)
				e.mu.Unlock()
				return
			}
			cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(changed)})
		}
		err := e.advanceGraphLocked(graph)
		if graph.timer != nil {
			cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(graph.timer.C)})
		}
		if err != nil {
			e.stopGraphLocked(graph, err)
			e.mu.Unlock()
			return
		}
		pending := false
		for _, node := range graph.nodes {
			pending = pending || node.State == GraphWaiting || node.State == GraphRunning
		}
		if !pending {
			e.mu.Unlock()
			return
		}
		var slots []string
		held := false
		for _, node := range graph.nodes {
			if node.State != GraphWaiting {
				continue
			}
			if run, _ := e.runs[node.RunID].journal.state(); run.Request.ModelSlot != "" {
				slots = append(slots, run.Request.ModelSlot)
			}
			held = held || strings.HasPrefix(node.Reason, ErrSlotUnavailable.Error())
		}
		var signIn *time.Timer
		if held {
			signIn = time.NewTimer(routes.SlotSignInWait)
			cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(signIn.C)},
				reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(signal)})
		}
		e.mu.Unlock()
		reflect.Select(cases)
		if signIn != nil {
			signIn.Stop()
		}
		signal = e.routes.SignInSignal()
		e.routes.CheckSlotSignIns(e.ctx, e.Roster, slots...)
	}
}

func (e *Engine) advanceGraphLocked(graph *graphRun) error {
	for range len(graph.nodes) {
		view := e.graphViewLocked(graph)
		byID := make(map[string]GraphNodeView)
		for _, node := range view.Nodes {
			byID[node.ID] = node
		}
		changed := false
		for i, node := range view.Nodes {
			if node.State != graph.nodes[i].State || node.Sequence != graph.nodes[i].Sequence {
				if err := e.recordGraphNodeLocked(graph, node); err != nil {
					return err
				}
				changed = true
			}
			if node.State != GraphWaiting {
				continue
			}
			active := e.runs[node.RunID]
			parent := e.runs[view.ParentRunID]
			parentRun, _ := parent.journal.state()
			switch {
			case active.ctx.Err() != nil:
				node.State, node.Reason = GraphCancelled, "run cancelled before graph node execution"
				if errors.Is(active.ctx.Err(), context.DeadlineExceeded) {
					node.State, node.Reason = GraphFailed, "run deadline exceeded before graph node execution"
				}
			case graph.cancel || parentRun.State != Running || e.closed:
				node.State, node.Reason = GraphCancelled, "graph owner stopped before node execution"
			default:
				ready := true
				for _, dependency := range node.After {
					source := byID[dependency]
					switch source.State {
					case GraphCompleted:
					case GraphRunning, GraphWaiting:
						ready = false
					default:
						node.State = GraphBlocked
						node.Reason = fmt.Sprintf("prerequisite %s run %s ended %s at sequence %d", source.ID, source.RunID, source.State, source.Sequence)
					}
				}
				if node.State == GraphWaiting && ready && e.graphWriterReadyLocked(node.RunID) && !e.graphReadsFullLocked(node.RunID) {
					start, err := e.graphGateLocked(graph, &node)
					if err != nil {
						return err
					}
					if !start {
						continue
					}
					if err := e.graphDependenciesLocked(graph, node); err != nil {
						return err
					}
					node.State = GraphRunning
					if err := e.recordGraphNodeLocked(graph, node); err != nil {
						return err
					}
					e.launchRunLocked(active)
					changed = true
					continue
				}
			}
			if node.State != GraphWaiting {
				if err := e.settleGraphNodeLocked(graph, node); err != nil {
					return err
				}
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return nil
}

func (e *Engine) graphWriterReadyLocked(id RunID) bool {
	run, _ := e.runs[id].journal.state()
	if !run.Request.AllowWrite && !run.Request.AllowExec {
		return true
	}
	if len(e.workspaceProcessesLocked(taskRoot(run))) != 0 {
		return false
	}
	for effect := range e.effects {
		other, _ := e.runs[effect].journal.state()
		if taskRoot(other) == taskRoot(run) && !writersDisjoint(run, other) {
			return false
		}
	}
	writers := 0
	for _, active := range e.runs {
		other, _ := active.journal.state()
		if other.ID != id && taskRoot(other) == taskRoot(run) && other.State == Running &&
			(other.Request.AllowWrite || other.Request.AllowExec) && !e.graphWaitingLocked(other.ID) &&
			!e.descendantLocked(id, other.ID) {
			if !writersDisjoint(run, other) {
				return false
			}
			writers++
		}
	}
	return writers < e.graphWritesLimitLocked(run)
}

func (e *Engine) settleGraphNodeLocked(graph *graphRun, node GraphNodeView) error {
	active := e.runs[node.RunID]
	defer active.releaseCredential()
	run, _ := active.journal.state()
	active.cancel()
	run.State, run.Error = State(node.State), node.Reason
	if node.State == GraphBlocked {
		run.State = Failed
	}
	if err := active.journal.append(Event{Kind: "state", Run: &run}); err != nil {
		return err
	}
	run, _ = active.journal.state()
	node.Sequence = run.Sequence
	node.PlanWait, node.SlotWait = nil, nil
	return e.recordGraphNodeLocked(graph, node)
}

func (e *Engine) stopGraphLocked(graph *graphRun, cause error) {
	for _, node := range graph.nodes {
		active := e.runs[node.RunID]
		active.cancel()
		e.Processes.CancelRun(string(node.RunID))
		e.cancelChildrenLocked(node.RunID)
		run, _ := active.journal.state()
		if node.State == GraphWaiting && run.State == Running {
			active.releaseCredential()
			run.State, run.Error = Failed, "graph coordination failed: "+cause.Error()
			if err := active.journal.append(Event{Kind: "state", Run: &run}); err != nil {
				continue
			}
		}
	}
}
