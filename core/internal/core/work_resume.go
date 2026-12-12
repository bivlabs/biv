package core

import (
	"github.com/bivlabs/biv/core/internal/control"
	"reflect"
)

type workAdmission struct {
	pairing  *control.Pairing
	mutation *MutationRecord
	commit   func(func() error) error
	sources  map[RunID]bool
}

func (e *Engine) workPendingItemLocked(ref WorkPendingRef) (PendingWorkItem, error) {
	if err := ref.validate(); err != nil {
		return PendingWorkItem{}, err
	}
	run, event, result, err := e.workReceiptLocked(ref.RunID, ref.ReceiptSequence)
	if err != nil {
		return PendingWorkItem{}, err
	}
	actual, err := workEventReference(event)
	if err != nil || actual.SHA256 != ref.ReceiptSHA256 {
		return PendingWorkItem{}, workError("work_pending_changed", "The pending receipt no longer matches its recorded reference.")
	}
	if ref.ItemIndex >= len(result.Remaining) {
		return PendingWorkItem{}, workError("work_pending_not_found", "This receipt has no such remaining item.")
	}
	return PendingWorkItem{Ref: ref, Workspace: run.Request.Workspace, SessionID: run.SessionID,
		Kind: result.Kind, Final: result.Final, Item: result.Remaining[ref.ItemIndex], ResumeState: "idle"}, nil
}

func (e *Engine) workAttemptsLocked(ref WorkPendingRef) ([]Run, error) {
	var attempts []Run
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if run.Request.WorkDisposition.Resume == nil || *run.Request.WorkDisposition.Resume != ref {
			continue
		}
		if e.quarantinedRunLocked(run.ID) {
			return nil, workError("work_pending_unavailable", "A previous attempt cannot be read safely.")
		}
		attempts = append(attempts, run)
	}
	return attempts, nil
}

func (e *Engine) workAttemptResultLocked(run Run) (uint64, *WorkDisposition, error) {
	j := e.runs[run.ID].journal
	j.mu.Lock()
	sequence, redacted := j.index.audit, j.index.outputRedacted
	j.mu.Unlock()
	if redacted {
		return 0, nil, workError("work_pending_unavailable", "A previous attempt's evidence is unavailable.")
	}
	if sequence == 0 || run.State != Completed {
		return 0, nil, nil
	}
	_, _, result, err := e.workReceiptLocked(run.ID, sequence)
	if refusal, ok := err.(*WorkDispositionError); ok &&
		(refusal.Code == "work_pending_not_found" || refusal.Code == "work_pending_not_final") {
		return 0, nil, nil
	}
	return sequence, result, err
}

func (e *Engine) workAttemptStateLocked(item *PendingWorkItem) (bool, error) {
	attempts, err := e.workAttemptsLocked(item.Ref)
	if err != nil {
		return false, err
	}
	var latest Run
	resolved := false
	for _, attempt := range attempts {
		if attempt.Request.Workspace != item.Workspace {
			return false, workError("work_pending_unavailable", "A resume attempt names a different workspace.")
		}
		if attempt.State == Running || e.hasRunningDescendantLocked(attempt.ID) {
			item.ResumeState = "running"
		}
		sequence, result, err := e.workAttemptResultLocked(attempt)
		if err != nil {
			return false, err
		}
		if result != nil && result.Resolves != nil && result.Resolves.Item == item.Ref &&
			result.Resolution != nil && result.Resolution.State == "reported_resolved" &&
			len(result.Resolution.Blockers) == 0 && len(result.Remaining) == 0 &&
			(result.Kind == "completed" || result.Kind == "answered") {
			resolved = true
		}
		if latest.ID == "" || attempt.CreatedAt.After(latest.CreatedAt) ||
			attempt.CreatedAt.Equal(latest.CreatedAt) && attempt.ID > latest.ID {
			latest = attempt
			item.LatestAttempt = &WorkAttempt{attempt.ID, attempt.State, sequence}
		}
	}
	return resolved, nil
}

func (e *Engine) admitWorkResumeLocked(request Request) error {
	ref := request.WorkDisposition.Resume
	if ref == nil {
		return nil
	}
	item, err := e.workPendingItemLocked(*ref)
	if err != nil {
		return err
	}
	if item.Workspace != request.Workspace {
		return workError("work_resume_invalid", "A pending item can be resumed only in its original workspace.")
	}
	resolved, err := e.workAttemptStateLocked(&item)
	if err != nil {
		return err
	}
	if resolved {
		return workError("work_pending_resolved", "This item already has a completed explicit resolution report.")
	}
	if item.ResumeState == "running" {
		return workError("work_pending_busy", "Another attempt is still working on this pending item.")
	}
	return nil
}

func workRequestConflict(recorded, submitted Request) error {
	if recorded.WorkDisposition.Version != 0 || submitted.WorkDisposition.Version != 0 ||
		!reflect.DeepEqual(recorded.WorkDisposition, submitted.WorkDisposition) {
		return workError("work_request_conflict", "This work request ID already names different content.")
	}
	return nil
}
