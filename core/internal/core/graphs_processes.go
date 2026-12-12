package core

import "github.com/bivlabs/biv/core/internal/processes"

func (e *Engine) workspaceProcessesLocked(rootID RunID) []processes.Record {
	var live []processes.Record
	for _, process := range e.Processes.List() {
		if process.State != processes.Running {
			continue
		}
		active, ok := e.runs[RunID(process.Owner.RunID)]
		if !ok {
			continue
		}
		run, _ := active.journal.state()
		if taskRoot(run) == rootID {
			live = append(live, process)
		}
	}
	return live
}

func (e *Engine) graphProcessActiveLocked(rootID, except RunID) bool {
	for _, process := range e.workspaceProcessesLocked(rootID) {
		id := RunID(process.Owner.RunID)
		if id == except {
			continue
		}
		run, _ := e.runs[id].journal.state()
		if _, ok := e.graphs[run.TeamID]; ok {
			return true
		}
	}
	return false
}
