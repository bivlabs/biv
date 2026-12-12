package core

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/bivlabs/biv/core/internal/drafts"
)

func sessionHeadLocked(runs map[RunID]*activeRun, key QueueKey) (Run, bool) {
	var head Run
	for _, active := range runs {
		run, _ := active.journal.state()
		if run.ParentRunID == "" && run.SessionID == key.SessionID && run.Request.Workspace == key.Workspace &&
			(head.ID == "" || run.SessionIndex > head.SessionIndex) {
			head = run
		}
	}
	return head, head.ID != ""
}

func (e *Engine) Queue(key QueueKey, after uint64) (QueueView, []QueueEvent, <-chan struct{}, error) {
	if err := key.Validate(); err != nil {
		return QueueView{}, nil, nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return QueueView{}, nil, nil, ErrClosed
	}
	if err := e.checkWorkspaceAvailableLocked(key.Workspace); err != nil {
		return QueueView{}, nil, nil, err
	}
	head, ok := sessionHeadLocked(e.runs, key)
	if !ok {
		return QueueView{}, nil, nil, ErrNotFound
	}
	q := e.queues[queueName(key)]
	if q == nil {
		if after != 0 {
			return QueueView{}, nil, nil, ErrInvalid
		}
		return QueueView{QueueKey: key, HeadRunID: head.ID, Policy: QueuePolicy{AfterRunID: head.ID},
			Items: []QueueItem{}}, nil, e.queuesChanged, nil
	}
	if after > uint64(len(q.events)) {
		return QueueView{}, nil, nil, ErrInvalid
	}
	view := QueueView{QueueKey: key, Revision: uint64(len(q.events)), HeadRunID: head.ID,
		Policy: q.policy, Hold: q.hold, Problem: q.problem, Items: []QueueItem{}, ConsumedDraftRevision: q.consumedDraft}
	if view.Policy.AfterRunID == "" {
		view.Policy.AfterRunID = head.ID
	}
	var past []QueueItem
	for _, id := range q.order {
		item := q.items[id]
		request, err := ParseRequest(item.Request)
		if err != nil {
			return QueueView{}, nil, nil, err
		}
		item.Request = request
		switch item.State {
		case "waiting", "submitting", "admitted", "running":
			view.Items = append(view.Items, item)
		default:
			past = append(past, item)
		}
	}
	view.OmittedItems = max(0, len(past)-16)
	view.Items = append(view.Items, past[max(0, len(past)-16):]...)
	return view, append([]QueueEvent(nil), q.events[after:]...), q.changed, nil
}

func (e *Engine) ChangeQueue(ctx context.Context, input QueueChange) (QueueEvent, error) {
	if err := ctx.Err(); err != nil {
		return QueueEvent{}, err
	}
	if err := input.Validate(); err != nil {
		return QueueEvent{}, err
	}
	if input.Request != nil {
		request, err := ParseRequest(*input.Request)
		if err != nil {
			return QueueEvent{}, err
		}
		input.Request = &request
		if request.Workspace != input.Workspace || request.SessionID != input.SessionID || request.Fork != nil {
			return QueueEvent{}, fmt.Errorf("%w: follow-up request must stay in its queue's session and workspace", ErrInvalid)
		}
		if err := refuseBroadWorkspace(request.Workspace); err != nil {
			return QueueEvent{}, err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.changeQueueLocked(ctx, input)
}

func (e *Engine) changeQueueLocked(ctx context.Context, input QueueChange) (QueueEvent, error) {
	if e.closed {
		return QueueEvent{}, ErrClosed
	}
	name := queueName(input.QueueKey)
	q := e.queues[name]
	if q != nil {
		if index, ok := q.receipts[input.RequestID]; ok {
			receipt := q.events[index]
			recorded := *receipt.Change
			if input.Request != nil && recorded.Request != nil && input.Request.AuthBindingID == "" {
				copy := *recorded.Request
				copy.AuthBindingID = ""
				recorded.Request = &copy
			}
			if input.Request != nil && recorded.Request != nil && recorded.Request.ClientID == "" {
				copy := *input.Request
				copy.ClientID = ""
				input.Request = &copy
			}
			if !reflect.DeepEqual(recorded, input) {
				return QueueEvent{}, fmt.Errorf("%w: queue mutation ID reused with different content", ErrConflict)
			}
			return receipt, nil
		}
	}
	if input.Action == "abandon" {
		return e.abandonQueueItemLocked(q, input)
	}
	if err := e.checkWorkspaceAvailableLocked(input.Workspace); err != nil {
		return QueueEvent{}, err
	}
	head, ok := sessionHeadLocked(e.runs, input.QueueKey)
	if !ok {
		return QueueEvent{}, ErrNotFound
	}
	if folderStopping(e, head.Request, nil) {
		return QueueEvent{}, ErrConflict
	}
	revision := uint64(0)
	policy := QueuePolicy{AfterRunID: head.ID}
	if q != nil {
		revision, policy = uint64(len(q.events)), q.policy
	}
	if input.ExpectedRevision != revision {
		return QueueEvent{}, fmt.Errorf("%w: queue revision changed; inspect before editing", ErrConflict)
	}
	if input.Request != nil {
		r := input.Request
		if r.ModelSlot == "" {
			if r.Provider != head.Request.Provider || r.Auth != head.Request.Auth || r.Model != head.Request.Model {
				return QueueEvent{}, fmt.Errorf("%w: queued work keeps the session's model route", ErrConflict)
			}
			if err := e.inheritAuthBinding(r, head.Request); err != nil {
				return QueueEvent{}, err
			}
		}
		if _, err := e.resolveImages(ctx, r.Images); err != nil {
			return QueueEvent{}, err
		}
		if _, err := e.intentRecord(*r); err != nil {
			return QueueEvent{}, err
		}
		if err := e.queueRequestAvailableLocked(name, input.ItemID, r.RequestID); err != nil {
			return QueueEvent{}, err
		}
	}
	var nextPolicy *QueuePolicy
	switch input.Action {
	case "add":
		if input.AfterRunID != head.ID {
			return QueueEvent{}, fmt.Errorf("%w: session head changed before enqueue", ErrConflict)
		}
		if input.DraftRevision != 0 {
			draft, err := e.Drafts.Get(ctx, drafts.Key{Workspace: input.Workspace, SessionID: string(input.SessionID)})
			if err != nil {
				return QueueEvent{}, err
			}
			if draft.Revision != input.DraftRevision || strings.TrimSpace(draft.Text) != input.Request.Prompt ||
				!slices.Equal(draft.Images, input.Request.Images) || !reflect.DeepEqual(draft.Intent, input.Request.Intent) {
				return QueueEvent{}, fmt.Errorf("%w: queue input differs from its saved draft revision", ErrConflict)
			}
		}
		if q == nil || !q.unsettled() {
			if policy.AfterRunID != head.ID {
				policy.ResumeFailure = ""
			}
			policy.AfterRunID = head.ID
			if head.State != Running && head.State != Completed && policy.ResumeFailure != head.ID {
				policy.Paused, policy.Reason = true, "predecessor ended "+string(head.State)
			}
			nextPolicy = &policy
		}
	case "edit", "withdraw", "move":
		if q == nil {
			return QueueEvent{}, ErrNotFound
		}
		item, ok := q.items[input.ItemID]
		if !ok || item.State != "waiting" {
			return QueueEvent{}, fmt.Errorf("%w: only waiting queue entries can be changed", ErrConflict)
		}
		if input.BeforeID != "" {
			target, ok := q.items[input.BeforeID]
			if !ok || target.State != "waiting" || target.ID == item.ID || slices.Index(q.order, target.ID) < 0 {
				return QueueEvent{}, fmt.Errorf("%w: move target is not another waiting entry", ErrInvalid)
			}
		}
	case "pause":
		reason := input.Reason
		if reason == "" {
			reason = "paused by operator"
		}
		policy.Paused, policy.Reason = true, reason
		nextPolicy = &policy
	case "resume":
		if input.AfterRunID != head.ID {
			return QueueEvent{}, fmt.Errorf("%w: inspect the current session head before resuming", ErrConflict)
		}
		policy.AfterRunID, policy.Paused, policy.Reason, policy.ResumeFailure = head.ID, false, "", ""
		if head.State != Running && head.State != Completed {
			policy.ResumeFailure = head.ID
		}
		nextPolicy = &policy
	}
	if input.Request != nil {
		count, size := 1, 0
		data, err := json.Marshal(input.Request)
		if err != nil {
			return QueueEvent{}, err
		}
		size += len(data)
		if q != nil {
			for _, item := range q.items {
				if item.ID == input.ItemID || item.State != "waiting" && item.State != "submitting" && item.State != "admitted" && item.State != "running" {
					continue
				}
				count++
				data, err := json.Marshal(item.Request)
				if err != nil {
					return QueueEvent{}, err
				}
				size += len(data)
			}
		}
		if count > 32 || size > 4<<20 {
			return QueueEvent{}, fmt.Errorf("%w: queue allows 32 unsettled entries and 4 MiB of request data", ErrConflict)
		}
	}
	if q == nil {
		directory := filepath.Join(e.config.Directory, "queues")
		var err error
		q, err = openQueue(filepath.Join(directory, name+".jsonl"), input.QueueKey)
		if err != nil {
			return QueueEvent{}, err
		}
		e.queues[name] = q
		close(e.queuesChanged)
		e.queuesChanged = make(chan struct{})
	}
	receipt, err := q.append(QueueEvent{Kind: "change", Change: &input, Policy: nextPolicy})
	if err != nil {
		return QueueEvent{}, err
	}
	e.startQueueLocked(q)
	return receipt, nil
}

func (e *Engine) abandonQueueItemLocked(q *followQueue, input QueueChange) (QueueEvent, error) {
	if q == nil {
		return QueueEvent{}, ErrNotFound
	}
	if input.ExpectedRevision != uint64(len(q.events)) {
		return QueueEvent{}, fmt.Errorf("%w: queue revision changed; inspect before editing", ErrConflict)
	}
	item, ok := q.items[input.ItemID]
	if !ok || item.State != "admitted" && item.State != "running" || !e.quarantinedRunLocked(item.RunID) {
		return QueueEvent{}, fmt.Errorf("%w: only an entry admitted as a damaged run can be abandoned", ErrConflict)
	}
	policy := q.policy
	policy.Paused, policy.Reason, policy.ResumeFailure = true, "queued run "+string(item.RunID)+" is a damaged record and was abandoned", ""
	return q.append(QueueEvent{Kind: "change", Change: &input, Policy: &policy})
}

func (e *Engine) queueRequestAvailableLocked(queue, item, requestID string) error {
	if e.quarantinedRequestLocked(requestID) {
		return ErrQuarantined
	}
	for _, active := range e.runs {
		run, _ := active.journal.state()
		if run.Request.RequestID == requestID {
			return fmt.Errorf("%w: queued request ID already belongs to an admitted run", ErrConflict)
		}
	}
	for name, q := range e.queues {
		for _, existing := range q.items {
			if name == queue && existing.ID == item {
				continue
			}
			if existing.Request.RequestID == requestID || existing.ID == requestID {
				return fmt.Errorf("%w: queued request ID already belongs to another entry", ErrConflict)
			}
		}
	}
	return nil
}

func (e *Engine) loadQueues() error {
	directory := filepath.Join(e.config.Directory, "queues")
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("%w: queue directory must be private", ErrInvalid)
	}
	files, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	for _, file := range files {
		if filepath.Ext(file.Name()) != ".jsonl" {
			continue
		}
		if !file.Type().IsRegular() {
			return fmt.Errorf("%w: queue journal must be a regular file", ErrInvalid)
		}
		stem := strings.TrimSuffix(file.Name(), ".jsonl")
		hash, err := hex.DecodeString(stem)
		if err != nil || len(hash) != 32 || hex.EncodeToString(hash) != stem {
			return fmt.Errorf("%w: invalid queue journal filename", ErrInvalid)
		}
		path := filepath.Join(directory, file.Name())
		q, err := openQueue(path, QueueKey{})
		if err != nil {
			return fmt.Errorf("open queue orchestration metadata %s: %w", file.Name(), err)
		}
		if len(q.events) == 0 {
			if err := errors.Join(q.file.Close(), os.Remove(path)); err != nil {
				return err
			}
			continue
		}
		e.queues[queueName(q.key)] = q
		if e.checkWorkspaceAvailableLocked(q.key.Workspace) != nil {
			continue
		}
		if damaged, ok := e.recovery.sessions[q.key.SessionID]; ok {
			q.problem = "queue session holds damaged run " + string(damaged) + "; continue in a new conversation"
			continue
		}
		if _, ok := sessionHeadLocked(e.runs, q.key); !ok {
			return fmt.Errorf("%w: queue session has no retained run", ErrInvalid)
		}
		anchor, ok := e.runs[q.policy.AfterRunID]
		if !ok {
			return fmt.Errorf("%w: queue predecessor is missing", ErrInvalid)
		}
		run, _ := anchor.journal.state()
		if run.ParentRunID != "" || run.SessionID != q.key.SessionID || run.Request.Workspace != q.key.Workspace {
			return fmt.Errorf("%w: queue predecessor belongs to another scope", ErrInvalid)
		}
	}
	return nil
}
