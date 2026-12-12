package core

import "sort"

type TaskSummary struct {
	ID          RunID          `json:"id"`
	ParentRunID RunID          `json:"parent_run_id,omitempty"`
	TeamID      string         `json:"team_id,omitempty"`
	State       State          `json:"state"`
	Sequence    uint64         `json:"sequence"`
	Error       string         `json:"error,omitempty"`
	GraphID     string         `json:"graph_id,omitempty"`
	GraphNode   *GraphNodeView `json:"graph_node,omitempty"`
	Line        string         `json:"line,omitempty"`
}

type TaskList struct {
	RootRunID     RunID         `json:"root_run_id"`
	MaxTasks      int           `json:"max_tasks"`
	ReservedTasks int           `json:"reserved_tasks"`
	TaskTurns     int           `json:"task_turns"`
	ReservedTurns int           `json:"reserved_turns"`
	Tasks         []TaskSummary `json:"tasks"`
}

func (e *Engine) Tasks(caller RunID) (TaskList, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	active, ok := e.runs[caller]
	if !ok {
		if e.quarantinedRunLocked(caller) {
			return TaskList{}, ErrQuarantined
		}
		return TaskList{}, ErrNotFound
	}
	from, _ := active.journal.state()
	if err := e.checkWorkspaceAvailableLocked(from.Request.Workspace); err != nil {
		return TaskList{}, err
	}
	rootID := taskRoot(from)
	rootActive, ok := e.runs[rootID]
	if !ok {
		return TaskList{}, ErrConflict
	}
	root, _ := rootActive.journal.state()
	list := TaskList{RootRunID: rootID, MaxTasks: helperCapLocked(root, rootActive.journal), TaskTurns: root.Request.TaskTurns}
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if taskRoot(run) != rootID {
			continue
		}
		if run.ParentRunID != "" {
			list.ReservedTasks++
			list.ReservedTurns += run.Request.MaxTurns
		}
		if e.relatedLocked(from, run) {
			graphID, node := e.graphNodeLocked(run.ID)
			summary := TaskSummary{ID: run.ID, ParentRunID: run.ParentRunID,
				TeamID: run.TeamID, State: run.State, Sequence: run.Sequence, Error: run.Error,
				GraphID: graphID, GraphNode: node}
			if from.ParentRunID == "" && from.Request.Loop.Version == 1 && run.TaskRequest != nil {
				summary.Line = run.TaskRequest.Line
			}
			list.Tasks = append(list.Tasks, summary)
		}
	}
	sort.Slice(list.Tasks, func(i, j int) bool { return list.Tasks[i].ID < list.Tasks[j].ID })
	return list, nil
}
