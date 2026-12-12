package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
)

func (e *Engine) DelegateTeam(ctx context.Context, parentID RunID, input TeamRequest) (TeamReceipt, error) {
	if err := ctx.Err(); err != nil {
		return TeamReceipt{}, err
	}
	input.Tasks = append([]TaskRequest(nil), input.Tasks...)
	var slots []string
	for _, task := range input.Tasks {
		slots = append(slots, task.ModelSlot)
	}
	checkChildSlotSignIns(ctx, e, parentID, slots...)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return TeamReceipt{}, ErrClosed
	}
	parentActive, ok := e.runs[parentID]
	if !ok {
		if e.quarantinedRunLocked(parentID) {
			return TeamReceipt{}, ErrQuarantined
		}
		return TeamReceipt{}, ErrNotFound
	}
	j := parentActive.journal
	fail := func(stage string, err error) (TeamReceipt, error) {
		return TeamReceipt{}, e.recordTeamAdmissionFailure(j, input, stage, err)
	}
	if !safeID.MatchString(input.RequestID) || len(input.Tasks) < 1 || len(input.Tasks) > 16 {
		return fail("request", fmt.Errorf("%w: team requires an ID and 1..16 members", ErrInvalid))
	}
	for i := range input.Tasks {
		if err := normalizeTaskWriteScope(&input.Tasks[i]); err != nil {
			return fail("request", err)
		}
	}
	j.mu.Lock()
	parent := j.run
	event, found, err := j.receiptLocked("team", input.RequestID)
	j.mu.Unlock()
	if err != nil {
		return TeamReceipt{}, err
	}
	if found {
		if !reflect.DeepEqual(event.Team.Request, input) {
			return fail("request", fmt.Errorf("%w: team request ID reused with different content", ErrConflict))
		}
		if event.Team.State != "accepted" {
			return *event.Team, fmt.Errorf("%w: recorded team admission failed", ErrConflict)
		}
		return *event.Team, nil
	}
	teamID := fmt.Sprintf("%x", sha256.Sum256([]byte("biv-core:team:"+string(parentID)+":"+input.RequestID)))
	var requests []Request
	origins := make([]taskOrigin, len(input.Tasks))
	seen, bytes := make(map[string]bool), 0
	for i, task := range input.Tasks {
		if seen[task.RequestID] {
			return fail("request", fmt.Errorf("%w: duplicate child request ID", ErrInvalid))
		}
		seen[task.RequestID] = true
		bytes += len(task.Prompt)
		if bytes > 1<<20 {
			return fail("request", fmt.Errorf("%w: team prompt total exceeds 1 MiB", ErrInvalid))
		}
		if _, found, err := e.previousTaskLocked(parentID, task, teamID); found || err != nil {
			return fail("request", fmt.Errorf("%w: child ID already belongs to recorded work", ErrConflict))
		}
		origins[i] = taskOrigin{parent: parent, request: task, team: teamID}
		request, err := e.taskRequestLocked(&origins[i])
		if err != nil {
			return fail("request", err)
		}
		request, err = bindBuildEvidenceLocked(e.goalEvidenceAnchorLocked, request)
		if err != nil {
			return fail("evidence", err)
		}
		requests = append(requests, request)
	}
	if err := e.taskBudgetLocked(parent, requests, input.Tasks); err != nil {
		return fail("budget", err)
	}
	if err := helperLendReadsLocked(e, parent, requests); err != nil {
		return fail("budget", err)
	}
	receipt := TeamReceipt{ID: teamID, ParentRunID: parentID, Request: input, State: "accepted"}
	var prepared []*activeRun
	var admissionErr error
	for i, request := range requests {
		active, run, err := e.recordRunLocked(request, 1, &origins[i])
		if err != nil {
			admissionErr = err
			break
		}
		prepared = append(prepared, active)
		receipt.Members = append(receipt.Members, run)
	}
	if admissionErr == nil {
		admissionErr = parentActive.journal.append(Event{Kind: "team_created", Team: &receipt})
	}
	if admissionErr != nil {
		receipt.State = "failed"
		cause := admissionErr
		for i, active := range prepared {
			admissionErr = errors.Join(admissionErr, e.abandonPreparedLocked(active, cause))
			receipt.Members[i], _ = active.journal.state()
		}
		return receipt, admissionErr
	}
	for _, active := range prepared {
		e.launchRunLocked(active)
	}
	return receipt, nil
}
