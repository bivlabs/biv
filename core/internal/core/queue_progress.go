package core

import (
	"fmt"
)

func (q *followQueue) setHold(text string, policy *QueuePolicy) (bool, error) {
	if q.hold == text && (policy == nil || *policy == q.policy) {
		return false, nil
	}
	_, err := q.append(QueueEvent{Kind: "hold", Hold: &text, Policy: policy})
	return true, err
}

func (e *Engine) recordQueuedRunLocked(q *followQueue, item QueueItem, id RunID) (bool, error) {
	active := e.runs[id]
	if active == nil {
		if e.quarantinedRunLocked(id) {
			return false, ErrQuarantined
		}
		return false, fmt.Errorf("%w: admitted queue run is missing", ErrInvalid)
	}
	j := active.journal
	j.mu.Lock()
	run, firstModel, terminal, waitReason := j.run, j.index.firstModel, j.index.terminalSequence, j.index.waitReason()
	j.mu.Unlock()
	if run.ParentRunID != "" || !sameAdmissionRequest(run.Request, item.Request) {
		return false, fmt.Errorf("%w: admitted queue run changed its request", ErrInvalid)
	}
	progress := QueueProgress{ItemID: item.ID, RunID: id, State: string(run.State), Sequence: run.Sequence, Error: run.Error}
	var policy *QueuePolicy
	hold := ""
	if run.State == Running {
		progress.State, progress.Sequence = "admitted", 1
		if firstModel != 0 {
			progress.State, progress.Sequence = "running", firstModel
		}
		hold = waitReason
	} else {
		if terminal != 0 {
			progress.Sequence = terminal
		}
		next := q.policy
		next.AfterRunID = run.ID
		if run.State == Completed {
			next.ResumeFailure = ""
		} else if next.ResumeFailure != run.ID {
			next.ResumeFailure = ""
			next.Paused, next.Reason = true, "queued run ended "+string(run.State)
		}
		policy = &next
	}
	if item.RunID == progress.RunID && item.State == progress.State && item.Sequence == progress.Sequence && item.Error == progress.Error {
		return q.setHold(hold, nil)
	}
	_, err := q.append(QueueEvent{Kind: "progress", Progress: &progress, Policy: policy, Hold: &hold})
	return true, err
}

func queueWaitReason(events []Event) string {
	questions := map[string]bool{}
	approvals := map[string]bool{}
	for _, event := range events {
		switch {
		case event.Kind == "question_requested" && event.Question != nil:
			questions[event.Question.ID] = event.Question.Spec.Required
		case event.Kind == "question_answered" && event.Answer != nil:
			delete(questions, event.Answer.QuestionID)
		case event.Kind == "approval_requested" && event.Approval != nil:
			approvals[event.Approval.ID] = true
		case event.Kind == "approval_decided" && event.ApprovalDecision != nil:
			delete(approvals, event.ApprovalDecision.ApprovalID)
		}
	}
	for _, required := range questions {
		if required {
			return "required question is waiting for an answer"
		}
	}
	if len(questions) != 0 {
		return "question is waiting for an answer"
	}
	if len(approvals) != 0 {
		return "action approval is waiting for a decision"
	}
	return "predecessor is running"
}
