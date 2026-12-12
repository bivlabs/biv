package core

import "github.com/bivlabs/biv/core/internal/provider"

func (e *Engine) previousAdmissionLocked(run Run) (*GraphAdmissionFailure, uint64, error) {
	var epoch uint64
	var goal *goalJournal
	if run.Request.Goal != nil {
		goal = e.goals[run.Request.Goal.ID]
		epoch = admissionControlSequence(goal)
	}
	check := func(j *journal) (*GraphAdmissionFailure, bool, error) {
		a, found, err := j.lastAdmission()
		if a != nil && a.ControlSequence != epoch {
			a = nil
		}
		return a, found, err
	}
	if a, found, err := check(e.runs[run.ID].journal); found || err != nil {
		return a, epoch, err
	}
	if goal != nil && run.ParentRunID == "" {
		for i := len(goal.events) - 1; i >= 0; i-- {
			ev := goal.events[i]
			if ev.Sequence <= epoch {
				break
			}
			if ev.Spend == nil || ev.Spend.Resource != "run" || ev.Spend.RunID == run.ID {
				continue
			}
			active := e.runs[ev.Spend.RunID]
			if active == nil {
				if e.quarantinedRunLocked(ev.Spend.RunID) {
					return nil, epoch, ErrQuarantined
				}
				continue
			}
			prior, _ := active.journal.state()
			if prior.ParentRunID != "" || prior.Request.Goal == nil || prior.Request.Goal.ID != goal.goal.ID {
				continue
			}
			if a, found, err := check(active.journal); found || err != nil {
				return a, epoch, err
			}
		}
		return nil, epoch, nil
	}
	history, _, err := sessionHistoryLocked(e.runs, run)
	if err != nil {
		return nil, epoch, err
	}
	for i := len(history) - 1; i >= 0; i-- {
		prior := history[i]
		if (prior.run.Request.Goal == nil) != (goal == nil) || goal != nil && prior.run.Request.Goal.ID != goal.goal.ID {
			break
		}
		if a, found, err := check(prior.journal); found || err != nil {
			return a, epoch, err
		}
	}
	return nil, epoch, nil
}

func admissionControlSequence(g *goalJournal) uint64 {
	for i := len(g.events) - 1; i >= 0; i-- {
		event := g.events[i]
		if event.Change != nil && (event.Change.Action == "resume" ||
			event.Change.Action == "note" && event.Change.OwnerInput != nil) {
			return event.Sequence
		}
	}
	return 0
}

func (e *Engine) blockedOperationAdmissionLocked(g *goalJournal, root Run) (*GraphAdmissionFailure, error) {
	if err := e.checkWorkspaceAvailableLocked(root.Request.Workspace); err != nil {
		return nil, err
	}
	epoch := admissionControlSequence(g)
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if taskRoot(run) != root.ID || run.Request.Goal == nil || run.Request.Goal.ID != g.goal.ID {
			continue
		}
		a, _, err := active.journal.lastAdmission()
		if err != nil {
			return nil, err
		}
		if a != nil && a.Blocked && a.ControlSequence == epoch {
			return a, nil
		}
	}
	return nil, nil
}

func (j *journal) indexAdmission(ev Event) {
	switch ev.Kind {
	case "graph_admission_failed", "task_admission_failed", "team_admission_failed", "command_admission_failed":
		if ev.GraphAdmission == nil || ev.GraphAdmission.Fingerprint == "" {
			return
		}
	case "graph_submitted", "task_spawned", "team_created", "command_started":
	case "file_write_finished":
		if ev.File == nil || ev.File.Outcome != "applied" {
			return
		}
	case "instruction_applied", "message":
		if ev.Owner == nil {
			return
		}
	default:
		return
	}
	j.index.selectEvent("admission_progress", ev.Sequence)
}

func (j *journal) lastAdmission() (*GraphAdmissionFailure, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.lastAdmissionLocked()
}

func (j *journal) lastAdmissionLocked() (*GraphAdmissionFailure, bool, error) {
	positions := j.index.selected["admission_progress"]
	for i := len(positions) - 1; i >= 0; i-- {
		ev, err := j.eventLocked(positions[i])
		if err != nil {
			return nil, false, err
		}
		switch ev.Kind {
		case "graph_admission_failed", "task_admission_failed", "team_admission_failed", "command_admission_failed":
			if a := ev.GraphAdmission; a != nil && a.Fingerprint != "" {
				return a, true, nil
			}
		case "graph_submitted", "task_spawned", "team_created", "command_started":
			return nil, true, nil
		case "file_write_finished":
			if ev.File != nil && ev.File.Outcome == "applied" {
				return nil, true, nil
			}
		case "message":
			if ev.Owner != nil && j.run.ParentRunID == "" && j.run.Request.Goal == nil &&
				ev.Message != nil && ev.Message.Role == provider.User && ev.Message.Content == j.run.Request.Prompt {
				return nil, true, nil
			}
		case "instruction_applied":
			if ev.Owner != nil && ev.TaskMessage == nil && ev.Instruction != nil {
				seq := j.index.first("instruction", ev.Instruction.RequestID)
				if seq != 0 {
					queued, err := j.eventLocked(seq)
					if err != nil {
						return nil, false, err
					}
					if queued.Owner != nil && queued.TaskMessage == nil && queued.Instruction != nil && queued.Instruction.Text == ev.Instruction.Text {
						return nil, true, nil
					}
				}
			}
		}
	}
	return nil, false, nil
}
