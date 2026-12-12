package core

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/desktop/screen"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/internal/tools/gate"
)

type ApprovalRequest = decisions.ApprovalRequest
type ApprovalDecision = decisions.ApprovalDecision

const askExceptWorkspaceEdit = "ask_except_workspace_edit"

func actionPolicy(policy, tool string) string {
	if policy != askExceptWorkspaceEdit {
		return policy
	}
	if tool == "edit_file" {
		return "guarded"
	}
	return "ask"
}

func approvalSubject(run Run, d ApprovalDecision) control.EffectSubject {
	return control.EffectSubject{Task: run.Request.ClientID, Workspace: run.Request.Workspace, Run: string(run.ID),
		ID: d.ApprovalID, Sequence: d.RequestedSequence, Digest: d.SHA256, Decision: d.Decision, Deadline: *run.DeadlineAt}
}

func DecidePaired(ctx context.Context, e *Engine, b *control.Pairing, who control.Principal, r Run, d ApprovalDecision, m MutationRecord) (Event, error) {
	if !IsProtectedApproval(d.ApprovalID) || r.DeadlineAt == nil || r.ParentRunID != "" {
		return Event{}, control.ErrForbidden
	}
	permit, err := b.Bind(who, approvalSubject(r, d))
	if err != nil {
		return Event{}, err
	}
	return e.DecideApproval(context.WithValue(ctx, mutationKey{}, &mutationPermit{decision: permit, ctx: ctx, record: m}), r.ID, d)
}

func IsProtectedApproval(id string) bool {
	return strings.HasPrefix(id, decisions.ProtectedApprovalPrefix)
}

type ApprovalView struct {
	ID        string `json:"id"`
	RunID     RunID  `json:"run_id"`
	State     string `json:"state"`
	Requested Event  `json:"requested"`
	Decided   *Event `json:"decided,omitempty"`
}

func (e *Engine) Approvals(id RunID) ([]ApprovalView, error) {
	e.mu.Lock()
	active := e.runs[id]
	e.mu.Unlock()
	if active == nil {
		return nil, ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := settleProtectedLocked(j, false, false); err != nil {
		return nil, err
	}
	run := j.run
	result := make([]ApprovalView, 0)
	indices := make(map[string]int)
	for _, sequence := range j.index.selected["approval"] {
		event, err := j.eventLocked(sequence)
		if err != nil {
			return nil, err
		}
		switch {
		case event.Kind == "approval_requested" && event.Approval != nil:
			state := "pending"
			if run.State != Running {
				state = "expired"
			}
			indices[event.Approval.ID] = len(result)
			result = append(result, ApprovalView{ID: event.Approval.ID, RunID: id, State: state, Requested: event})
		case event.Kind == "approval_decided" && event.ApprovalDecision != nil:
			if index, ok := indices[event.ApprovalDecision.ApprovalID]; ok {
				state := "approved"
				if event.ApprovalDecision.Decision == "deny" {
					state = "denied"
				} else if event.ApprovalDecision.Decision == "expired" {
					state = "expired"
				}
				copy := event
				result[index].State, result[index].Decided = state, &copy
			}
		}
	}
	return result, nil
}

func (e *Engine) DecideApproval(ctx context.Context, id RunID, input ApprovalDecision) (Event, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	if err := input.Validate(); err != nil {
		return Event{}, err
	}
	e.mu.Lock()
	active, found := e.runs[id]
	closed := e.closed
	e.mu.Unlock()
	if !found {
		return Event{}, ErrNotFound
	}
	if closed {
		return Event{}, ErrClosed
	}
	j := active.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	protected := IsProtectedApproval(input.ApprovalID)
	if protected {
		if err := settleProtectedLocked(j, false, false); err != nil {
			return Event{}, err
		}
	}
	sequence := j.index.first("approval_decision", input.RequestID)
	targetSequence := j.index.first("approval_target", input.ApprovalID)
	if targetSequence != 0 && (protected || sequence == 0 || targetSequence < sequence) {
		winner, err := j.eventLocked(targetSequence)
		if err != nil {
			return Event{}, err
		}
		return Event{}, &DecidedError{reason: "approval already decided", Winner: winner}
	}
	if sequence != 0 {
		event, err := j.eventLocked(sequence)
		if err != nil {
			return Event{}, err
		}
		if *event.ApprovalDecision != input {
			return Event{}, fmt.Errorf("%w: approval decision ID reused with different content", ErrConflict)
		}
		return event, nil
	}
	if j.run.State != Running || active.ctx == nil || active.ctx.Err() != nil {
		if j.index.terminalSequence != 0 && j.index.first("approval_request", input.ApprovalID) == input.RequestedSequence {
			winner, err := j.eventLocked(j.index.terminalSequence)
			if err != nil {
				return Event{}, err
			}
			return Event{}, &DecidedError{reason: "approval is no longer pending in a live run", Winner: winner}
		}
		return Event{}, fmt.Errorf("%w: approval is no longer pending in a live run", ErrConflict)
	}
	if input.RequestedSequence > j.run.Sequence {
		return Event{}, ErrNotFound
	}
	request, err := j.eventLocked(input.RequestedSequence)
	if err != nil {
		return Event{}, err
	}
	if request.Kind != "approval_requested" || request.Approval == nil || request.Approval.ID != input.ApprovalID {
		return Event{}, ErrNotFound
	}
	if request.Approval.SHA256 != input.SHA256 {
		return Event{}, fmt.Errorf("%w: approval digest differs from the requested action", ErrConflict)
	}
	return permitFrom(ctx).appendLocked(j, Event{Kind: "approval_decided", ApprovalDecision: &input})
}

func (r runTools) awaitApproval(ctx context.Context, call provider.ToolCall, danger *tools.Danger) error {
	request := ApprovalRequest{ID: rand.Text(), Workspace: r.run.Request.Workspace, ToolCall: call, Danger: danger}
	var err error
	confirmation := gate.PendingConfirmation(ctx)
	if confirmation != nil {
		request.ID = decisions.ProtectedApprovalPrefix + request.ID
		request.SHA256, err = decisions.ProtectedDigest(string(r.run.ID), request, confirmation.State)
	} else {
		request.SHA256, err = decisions.ApprovalDigest(request.Workspace, request.ToolCall)
	}
	if err != nil {
		return err
	}
	r.engine.mu.Lock()
	active := r.engine.runs[r.run.ID]
	r.engine.mu.Unlock()
	j := active.journal
	j.mu.Lock()
	count := j.index.approvalCount
	switch {
	case ctx.Err() != nil:
		err = ctx.Err()
	case j.run.State != Running:
		err = ErrConflict
	case confirmation != nil && (j.run.DeadlineAt == nil || !r.engine.now().Before(*j.run.DeadlineAt)):
		err = tools.ErrPermission
	case count >= decisions.MaxApprovals:
		err = fmt.Errorf("%w: run approval limit reached", ErrConflict)
	default:
		event := Event{Kind: "approval_requested", Approval: &request}
		if r.run.Request.Loop.Version == 1 {
			event.Computer = screen.Approval(danger)
		}
		if confirmation != nil {
			err = j.flushLocked()
			if err == nil {
				j.approvalLife = approvalLifetime{ctx: active.ctx, now: r.engine.now}
				hold := approvalCheckpoint(j.run, request, j.run.Sequence+1)
				event.Hold = &hold
			}
		}
		if err == nil {
			_, err = j.appendReservedLocked(event, 4096)
		}
	}
	cursor := j.run.Sequence
	j.mu.Unlock()
	if err != nil {
		return err
	}
	for {
		run, events, changed, err := j.batch(cursor)
		if err != nil {
			return err
		}
		for _, event := range events {
			cursor = event.Sequence
			if d := event.ApprovalDecision; event.Kind == "approval_decided" && d != nil && d.ApprovalID == request.ID {
				if d.Decision != "approve" {
					if d.Decision == "expired" {
						return fmt.Errorf("%w: approval expired", tools.ErrPermission)
					}
					return fmt.Errorf("%w: operator denied action %s", tools.ErrPermission, request.ID)
				}
				if confirmation != nil {
					check := confirmation.Check
					confirmation.Check = func(ctx context.Context) error {
						err := check(ctx)
						j.mu.Lock()
						defer j.mu.Unlock()
						if j.run.State != Running || !r.engine.now().Before(*j.run.DeadlineAt) {
							return tools.ErrPermission
						}
						if ctx.Err() != nil {
							return ctx.Err()
						}
						return err
					}
				}
				return ctx.Err()
			}
		}
		if cursor < run.Sequence {
			continue
		}
		if run.State != Running {
			return errors.Join(ErrConflict, ctx.Err())
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

type approvalLifetime struct {
	ctx context.Context
	now func() time.Time
}

func approvalCheckpoint(run Run, q ApprovalRequest, seq uint64) decisions.HoldRecord {
	ref := decisions.HoldRef{ID: q.ID, Sequence: seq, SHA256: q.SHA256}
	h := decisions.Hold{HoldRef: ref, Kind: decisions.ApprovalHold, Root: taskRoot(run),
		Thread: string(run.SessionID), CallID: q.ToolCall.ID, Cursor: seq - 1}
	if run.DeadlineAt != nil {
		h.Deadline = *run.DeadlineAt
	}
	return decisions.HoldRecord{Hold: h, Decision: decisions.HoldDecision{HoldRef: ref, Outcome: decisions.HoldPending}}
}

func pendingApprovalLocked(j *journal, id string) (decisions.HoldRecord, error) {
	if !j.index.approvals[id] {
		return decisions.HoldRecord{}, ErrConflict
	}
	req, err := j.eventLocked(j.index.first("approval_request", id))
	if err != nil {
		return decisions.HoldRecord{}, err
	}
	if req.Hold != nil {
		return *req.Hold, nil
	}
	return approvalCheckpoint(j.run, *req.Approval, req.Sequence), nil
}

func commitProtectedDecisionLocked(j *journal, event Event) (Event, error) {
	d := event.ApprovalDecision
	rec, err := pendingApprovalLocked(j, d.ApprovalID)
	if err != nil {
		return Event{}, err
	}
	life := j.approvalLife
	if life.ctx == nil || life.ctx.Err() != nil || j.run.State != Running {
		if err := settleProtectedLocked(j, false, false); err != nil {
			return Event{}, err
		}
		return Event{}, ErrConflict
	}
	outcome := decisions.HoldApproved
	if d.Decision == "deny" {
		outcome = decisions.HoldDenied
	}
	ref := decisions.HoldRef{ID: d.ApprovalID, Sequence: d.RequestedSequence, SHA256: d.SHA256}
	if err := rec.DecidePending(life.now(), decisions.HoldDecision{HoldRef: ref, Key: d.RequestID, Outcome: outcome}); err != nil {
		return Event{}, errors.Join(ErrConflict, err)
	}
	if rec.Decision.Outcome == decisions.HoldExpired {
		winner, err := writeRevocationLocked(j, rec)
		if err != nil {
			return Event{}, err
		}
		return Event{}, &DecidedError{reason: "approval expired", Winner: winner}
	}
	event.Hold = &rec
	return j.appendReservedLocked(event, 0)
}

func writeRevocationLocked(j *journal, rec decisions.HoldRecord) (Event, error) {
	decision := "expired"
	if rec.Decision.Outcome == decisions.HoldDenied {
		decision = "deny"
	}
	ref := rec.Hold.HoldRef
	d := ApprovalDecision{RequestID: rand.Text(), ApprovalID: ref.ID, RequestedSequence: ref.Sequence, SHA256: ref.SHA256, Decision: decision}
	return j.appendReservedLocked(Event{Kind: "approval_decided", ApprovalDecision: &d, Hold: &rec}, 0)
}

func settleProtectedLocked(j *journal, ending, stopped bool) error {
	var ids []string
	for id := range j.index.approvals {
		if IsProtectedApproval(id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		rec, err := pendingApprovalLocked(j, id)
		if err != nil {
			return err
		}
		now := time.Now
		if j.approvalLife.now != nil {
			now = j.approvalLife.now
		}
		live := j.approvalLife.ctx
		at := now()
		if ending || live == nil || live.Err() != nil {
			rec.RevokePending(at, stopped || live != nil && errors.Is(live.Err(), context.Canceled))
		} else if !rec.ExpireIfDue(at) {
			continue
		}
		if _, err := writeRevocationLocked(j, rec); err != nil {
			return err
		}
	}
	return nil
}

type DecidedError struct {
	reason string
	Winner Event
}

func (e *DecidedError) Error() string {
	return ErrConflict.Error() + ": " + e.reason
}
func (e *DecidedError) Unwrap() error { return ErrConflict }
