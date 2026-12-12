package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/sessions"
)

type workCursor struct {
	Workspace string         `json:"workspace"`
	After     WorkPendingRef `json:"after"`
}

func comparePending(a, b WorkPendingRef) int {
	if order := strings.Compare(string(a.RunID), string(b.RunID)); order != 0 {
		return order
	}
	if a.ReceiptSequence < b.ReceiptSequence {
		return -1
	}
	if a.ReceiptSequence > b.ReceiptSequence {
		return 1
	}
	if a.ItemIndex < b.ItemIndex {
		return -1
	}
	if a.ItemIndex > b.ItemIndex {
		return 1
	}
	return 0
}

func (e *Engine) pendingSourceIDsLocked(workspace string, allowed map[RunID]bool) (map[WorkPendingRef][]RunID, error) {
	if err := e.checkWorkspaceAvailableLocked(workspace); err != nil {
		return nil, workError("work_pending_unavailable", "Work records in this workspace are unavailable.")
	}
	sources := map[WorkPendingRef][]RunID{}
	for id, active := range e.runs {
		if !allowed[id] {
			continue
		}
		run, _ := active.journal.state()
		if run.Request.Workspace != workspace || run.ParentRunID != "" || run.Request.Import != nil ||
			run.Request.WorkDisposition.Version != 1 || run.State != Completed {
			continue
		}
		sequence, result, err := e.workAttemptResultLocked(run)
		if err != nil {
			return nil, err
		}
		if result == nil || len(result.Remaining) == 0 {
			continue
		}
		_, receipt, _, err := e.workReceiptLocked(id, sequence)
		if err != nil {
			return nil, err
		}
		reference, err := workEventReference(receipt)
		if err != nil {
			return nil, err
		}
		for index := range result.Remaining {
			ref := WorkPendingRef{id, sequence, reference.SHA256, index}
			source := Run{Request: Request{WorkDisposition: WorkDispositionRequest{Version: 1, Resume: &ref}}}
			ids := append(e.workSourceIDsLocked(source), workResultSourceIDs(result)...)
			slices.Sort(ids)
			sources[ref] = slices.Compact(ids)
		}
	}
	return sources, nil
}

func (e *Engine) PendingWork(ctx context.Context, workspace string, limit int, cursor string, access WorkAccess) (PendingWork, error) {
	if !sessions.ValidLabelWorkspace(workspace) || limit < 1 || limit > 200 {
		return PendingWork{}, workError("work_disposition_invalid", "Pending work requires an exact workspace and limit from 1 to 200.")
	}
	after := WorkPendingRef{}
	if cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || len(cursor) > 2048 {
			return PendingWork{}, workError("work_pending_cursor_invalid", "The pending-work cursor is invalid.")
		}
		fields, err := observationObject(raw, "workspace", "after")
		var decoded workCursor
		if err != nil || len(fields) != 2 || json.Unmarshal(raw, &decoded) != nil || decoded.Workspace != workspace {
			return PendingWork{}, workError("work_pending_cursor_invalid", "The pending-work cursor does not name this workspace.")
		}
		after = decoded.After
	}
	if err := ctx.Err(); err != nil {
		return PendingWork{}, err
	}
	e.mu.Lock()
	roots := []RunID{}
	for id, active := range e.runs {
		run, _ := active.journal.state()
		if run.Request.Workspace == workspace && run.ParentRunID == "" && run.Request.Import == nil &&
			run.Request.WorkDisposition.Version == 1 && run.State == Completed {
			roots = append(roots, id)
		}
	}
	e.mu.Unlock()
	allowed := map[RunID]bool{}
	for _, id := range roots {
		if err := ctx.Err(); err != nil {
			return PendingWork{}, err
		}
		if access.Run == nil || access.Run(id) {
			allowed[id] = true
		}
	}
	e.mu.Lock()
	sources, err := e.pendingSourceIDsLocked(workspace, allowed)
	e.mu.Unlock()
	if err != nil {
		return PendingWork{}, err
	}
	authorized := map[WorkPendingRef]map[RunID]bool{}
	for ref, ids := range sources {
		grants, err := workGrants(ctx, ids, access)
		if errors.Is(err, ErrWorkSourcePermission) {
			continue
		}
		if err != nil {
			return PendingWork{}, err
		}
		authorized[ref] = grants
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return PendingWork{}, err
	}
	current, err := e.pendingSourceIDsLocked(workspace, allowed)
	if err != nil {
		return PendingWork{}, err
	}
	view := PendingWork{Version: 1, ObservedAt: e.now(), Items: []PendingWorkItem{}}
	for ref, grants := range authorized {
		ids, exists := current[ref]
		if !exists || cursor != "" && comparePending(ref, after) <= 0 {
			continue
		}
		if !workSourcesAllowed(ids, grants) {
			return PendingWork{}, workError("work_pending_unavailable", "Pending-work sources changed during observation.")
		}
		item, err := e.workPendingItemLocked(ref)
		if err != nil {
			return PendingWork{}, err
		}
		resolved, err := e.workAttemptStateLocked(&item)
		if err != nil {
			return PendingWork{}, err
		}
		if !resolved {
			view.Items = append(view.Items, item)
		}
	}
	slices.SortFunc(view.Items, func(a, b PendingWorkItem) int { return comparePending(a.Ref, b.Ref) })
	if len(view.Items) > limit {
		view.Items = view.Items[:limit]
		raw, err := json.Marshal(workCursor{workspace, view.Items[len(view.Items)-1].Ref})
		if err != nil {
			return PendingWork{}, err
		}
		view.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
	}
	return view, nil
}
