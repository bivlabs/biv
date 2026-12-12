package core

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/tools"
)

type LSPEditRequest struct {
	RequestID string           `json:"request_id"`
	ServerID  string           `json:"server_id"`
	Query     lsp.QueryRequest `json:"query"`
}

type LSPEditReview struct {
	Request LSPEditRequest `json:"request"`
	Reply   LSPQueryReply  `json:"reply"`
}

type LSPEditDecision struct {
	RequestID      string `json:"request_id"`
	ReviewSequence uint64 `json:"review_sequence"`
	CandidateIndex int    `json:"candidate_index"`
	SHA256         string `json:"sha256"`
	Decision       string `json:"decision"`
}

type LSPEditReceipt struct {
	Input                LSPEditDecision          `json:"input"`
	State                string                   `json:"state"`
	Files                []tools.TextChangeResult `json:"files"`
	Error                string                   `json:"error,omitempty"`
	SynchronizationError string                   `json:"synchronization_error,omitempty"`
}

func (j *journal) findLSPEditReviewLocked(input LSPEditRequest) (Event, bool, error) {
	event, found, err := j.receiptLocked("lsp_review", input.RequestID)
	if err != nil || !found {
		return event, found, err
	}
	if !reflect.DeepEqual(event.LSPEditReview.Request, input) {
		return Event{}, true, fmt.Errorf("%w: LSP review ID reused with different query", ErrConflict)
	}
	return event, true, nil
}

func (e *Engine) ReviewLSPEdit(ctx context.Context, id RunID, input LSPEditRequest) (Event, error) {
	if !safeID.MatchString(input.RequestID) || !safeID.MatchString(input.ServerID) {
		return Event{}, ErrInvalid
	}
	switch input.Query.Method {
	case "rename", "code_action", "formatting", "completion":
	default:
		return Event{}, fmt.Errorf("%w: LSP edit review needs an edit-capable query", ErrInvalid)
	}
	if err := input.Query.Validate(); err != nil {
		return Event{}, err
	}
	body, err := json.Marshal(input)
	if err != nil || len(body) > 64<<10 {
		return Event{}, errors.Join(ErrInvalid, err)
	}
	input = LSPEditRequest{}
	if err := json.Unmarshal(body, &input); err != nil {
		return Event{}, err
	}
	e.mu.Lock()
	active := e.runs[id]
	quarantined := e.quarantinedRunLocked(id)
	e.mu.Unlock()
	if active == nil {
		if quarantined {
			return Event{}, ErrQuarantined
		}
		return Event{}, ErrNotFound
	}
	j := active.journal
	j.mu.Lock()
	run := j.run
	receipt, found, readErr := j.findLSPEditReviewLocked(input)
	j.mu.Unlock()
	if found || readErr != nil {
		return receipt, readErr
	}
	e.mu.Lock()
	availableErr := e.checkWorkspaceAvailableLocked(run.Request.Workspace)
	e.mu.Unlock()
	if availableErr != nil {
		return Event{}, availableErr
	}
	server, err := e.LSP.Snapshot(input.ServerID)
	if err != nil {
		return Event{}, err
	}
	if server.Request.Workspace != run.Request.Workspace || server.State != "running" {
		return Event{}, fmt.Errorf("%w: selected language server is not running in this workspace", ErrConflict)
	}
	result, queryErr := e.LSP.Query(ctx, input.ServerID, input.Query)
	if queryErr != nil && result.ServerID == "" {
		return Event{}, queryErr
	}
	review := LSPEditReview{Request: input, Reply: LSPQueryReply{Result: result}}
	if queryErr != nil {
		review.Reply.Error = queryErr.Error()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Event{}, ErrClosed
	}
	j = e.runs[id].journal
	j.mu.Lock()
	defer j.mu.Unlock()
	if receipt, found, err := j.findLSPEditReviewLocked(input); found {
		return receipt, err
	}
	return j.appendReservedLocked(Event{Kind: "lsp_edit_reviewed", LSPEditReview: &review}, 256<<10)
}

func (e *Engine) DecideLSPEdit(ctx context.Context, id RunID, input LSPEditDecision) (Event, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	hash, err := hex.DecodeString(input.SHA256)
	if !safeID.MatchString(input.RequestID) || input.ReviewSequence == 0 || input.CandidateIndex < 0 ||
		err != nil || len(hash) != 32 || input.Decision != "approve" && input.Decision != "deny" {
		return Event{}, ErrInvalid
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return Event{}, ErrClosed
	}
	active := e.runs[id]
	if active == nil {
		if e.quarantinedRunLocked(id) {
			return Event{}, ErrQuarantined
		}
		return Event{}, ErrNotFound
	}
	j := active.journal
	run, prior, review, err := func() (Run, *Event, *LSPEditReview, error) {
		j.mu.Lock()
		defer j.mu.Unlock()
		var prior *Event
		requests := j.index.receipts["lsp_decision"][input.RequestID]
		candidates := j.index.receipts["lsp_candidate"][editCandidateKey(input.ReviewSequence, input.CandidateIndex)]
		for a, b := 0, 0; a < len(requests) || b < len(candidates); {
			var sequence uint64
			if b == len(candidates) || a < len(requests) && requests[a] < candidates[b] {
				sequence = requests[a]
				a++
			} else {
				sequence = candidates[b]
				b++
				if a < len(requests) && requests[a] == sequence {
					a++
				}
			}
			event, err := j.eventLocked(sequence)
			if err != nil {
				return Run{}, nil, nil, err
			}
			receipt := event.LSPEditReceipt
			if receipt.Input.RequestID == input.RequestID {
				if receipt.Input != input {
					return Run{}, nil, nil, fmt.Errorf("%w: LSP decision ID reused with different content", ErrConflict)
				}
				prior = &event
			} else {
				return Run{}, nil, nil, fmt.Errorf("%w: this candidate was already decided; inspect the receipt or prepare a fresh review", ErrConflict)
			}
		}
		if prior != nil {
			return j.run, prior, nil, nil
		}
		if input.ReviewSequence > j.run.Sequence {
			return Run{}, nil, nil, ErrNotFound
		}
		event, err := j.eventLocked(input.ReviewSequence)
		return j.run, nil, event.LSPEditReview, err
	}()
	if err != nil {
		return Event{}, err
	}
	if prior != nil {
		return *prior, nil
	}
	if err := e.checkWorkspaceAvailableLocked(run.Request.Workspace); err != nil {
		return Event{}, err
	}
	if review == nil || input.CandidateIndex >= len(review.Reply.Result.Candidates) {
		return Event{}, ErrNotFound
	}
	candidate := review.Reply.Result.Candidates[input.CandidateIndex]
	if review.Reply.Error != "" || !candidate.Available || candidate.SHA256 != input.SHA256 ||
		candidate.Index != input.CandidateIndex || !review.Reply.Result.Current {
		return Event{}, fmt.Errorf("%w: selected LSP candidate is not the exact available preview", ErrConflict)
	}
	receipt := LSPEditReceipt{Input: input, State: "denied", Files: []tools.TextChangeResult{}}
	if input.Decision == "deny" {
		j.mu.Lock()
		defer j.mu.Unlock()
		return j.appendLocked(Event{Kind: "lsp_edit_finished", LSPEditReceipt: &receipt})
	}
	if run.Request.Mode != "work" || !run.Request.AllowWrite {
		return Event{}, tools.ErrPermission
	}
	if err := e.reviewIdleLocked(run); err != nil {
		return Event{}, err
	}
	changes := make([]tools.TextChange, 0, len(candidate.Files))
	for _, file := range candidate.Files {
		changes = append(changes, tools.TextChange{Path: file.Path, BeforeSHA256: file.BeforeSHA256,
			AfterSHA256: file.AfterSHA256, Text: file.Text})
	}
	started := false
	var results []tools.TextChangeResult
	var applyErr error
	err = e.LSP.WithCurrentDocuments(ctx, review.Request.ServerID, review.Reply.Result.Documents, func(effectCtx context.Context) error {
		receipt.State = "attempted"
		j.mu.Lock()
		_, appendErr := j.appendReservedLocked(Event{Kind: "lsp_edit_started", LSPEditReceipt: &receipt}, 256<<10)
		j.mu.Unlock()
		if appendErr != nil {
			return appendErr
		}
		started = true
		executor := e.workspaceTools(run.Request.Workspace)
		executor.Policy = tools.Policy{Write: true}
		results, applyErr = executor.ApplyTextChanges(effectCtx, "", changes)
		return applyErr
	})
	if !started {
		return Event{}, err
	}
	outcome := LSPEditReceipt{Input: input, State: "applied", Files: results}
	if outcome.Files == nil {
		outcome.Files = []tools.TextChangeResult{}
	}
	if applyErr != nil {
		outcome.State, outcome.Error = "failed", applyErr.Error()
		for _, file := range results {
			if file.State == "applied" {
				outcome.State = "partial"
			}
			if file.State == "unverified" {
				outcome.State = "unverified"
				break
			}
		}
	}
	var syncErr *lsp.SynchronizationError
	if errors.As(err, &syncErr) {
		outcome.SynchronizationError = syncErr.Error()
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.appendLocked(Event{Kind: "lsp_edit_finished", LSPEditReceipt: &outcome})
}
