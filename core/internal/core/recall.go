package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/bivlabs/biv/core/internal/images"
)

type Recall struct {
	RequestID string    `json:"request_id"`
	Workspace string    `json:"workspace"`
	SessionID SessionID `json:"session_id"`
}

type RecalledInput struct {
	Source    string       `json:"source"`
	RequestID string       `json:"request_id"`
	ItemID    string       `json:"item_id,omitempty"`
	Text      string       `json:"text"`
	Images    []images.Ref `json:"images,omitempty"`
	Time      time.Time    `json:"time"`
}

type RecallReceipt struct {
	RequestID string          `json:"request_id"`
	RunID     RunID           `json:"run_id"`
	Stopped   bool            `json:"stopped"`
	Inputs    []RecalledInput `json:"inputs"`
}

type InputWithdrawal struct {
	RequestID string          `json:"request_id"`
	Stop      bool            `json:"stop"`
	Steers    []RecalledInput `json:"steers"`
	FollowUps []RecalledInput `json:"follow_ups"`
}

func (e *Engine) Recall(ctx context.Context, input Recall, stop bool) (RecallReceipt, error) {
	if err := ctx.Err(); err != nil {
		return RecallReceipt{}, err
	}
	if !safeID.MatchString(input.RequestID) || !safeID.MatchString(string(input.SessionID)) || !filepath.IsAbs(input.Workspace) {
		return RecallReceipt{}, fmt.Errorf("%w: a recall needs an ID, a session and an absolute workspace", ErrInvalid)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return RecallReceipt{}, ErrClosed
	}
	key := QueueKey{Workspace: input.Workspace, SessionID: input.SessionID}
	head, ok := sessionHeadLocked(e.runs, key)
	if !ok {
		return RecallReceipt{}, ErrNotFound
	}
	if e.quarantinedRunLocked(head.ID) {
		return RecallReceipt{}, ErrQuarantined
	}
	active := e.runs[head.ID]
	q := e.queues[queueName(key)]
	receipt := RecallReceipt{RequestID: input.RequestID, RunID: head.ID, Inputs: []RecalledInput{}}
	recorded, found, err := active.journal.recordedWithdrawal(input.RequestID, stop)
	if err != nil {
		return RecallReceipt{}, err
	}
	if found {
		receipt.Stopped = recorded.Stop
		receipt.Inputs = sortedRecall(recorded.Steers, recorded.FollowUps)
		return receipt, nil
	}
	followUps := recalledBy(q, input.RequestID)
	if len(followUps) == 0 {
		if followUps, err = withdrawFollowUps(q, key, input.RequestID); err != nil {
			return RecallReceipt{}, err
		}
	}
	withdrawal, running, err := active.journal.withdraw(input.RequestID, stop, followUps)
	if err != nil {
		return RecallReceipt{}, err
	}
	if stop && running {
		if err := e.cancelLocked(head.ID, active); err != nil {
			return RecallReceipt{}, err
		}
		receipt.Stopped = true
	}
	receipt.Inputs = sortedRecall(withdrawal.Steers, followUps)
	return receipt, nil
}

func sortedRecall(steers, followUps []RecalledInput) []RecalledInput {
	inputs := append(append([]RecalledInput{}, steers...), followUps...)
	sort.SliceStable(inputs, func(a, b int) bool { return inputs[a].Time.Before(inputs[b].Time) })
	return inputs
}

func (j *journal) recordedWithdrawal(requestID string, stop bool) (InputWithdrawal, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	event, found, err := j.receiptLocked("withdrawal", requestID)
	if !found || err != nil {
		return InputWithdrawal{}, found, err
	}
	if event.Withdrawal == nil || event.Withdrawal.Stop != stop {
		return InputWithdrawal{}, true, fmt.Errorf("%w: recall ID reused for another action", ErrConflict)
	}
	return *event.Withdrawal, true, nil
}

func (j *journal) withdraw(requestID string, stop bool, followUps []RecalledInput) (InputWithdrawal, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	withdrawal := InputWithdrawal{RequestID: requestID, Stop: stop, Steers: []RecalledInput{}, FollowUps: followUps}
	if withdrawal.FollowUps == nil {
		withdrawal.FollowUps = []RecalledInput{}
	}
	if j.run.State != Running {
		return withdrawal, false, nil
	}
	for _, queued := range j.index.pending {
		event, err := j.eventLocked(queued.sequence)
		if err != nil {
			return InputWithdrawal{}, false, err
		}
		if event.Instruction == nil || event.TaskMessage != nil {
			continue
		}
		withdrawal.Steers = append(withdrawal.Steers, RecalledInput{Source: "steer", RequestID: event.Instruction.RequestID,
			Text: event.Instruction.Text, Images: event.Instruction.Images, Time: event.Time})
	}
	if _, err := j.appendLocked(Event{Kind: "instructions_withdrawn", Withdrawal: &withdrawal}); err != nil {
		return InputWithdrawal{}, false, err
	}
	return withdrawal, true, nil
}

func recallChangeID(requestID, itemID string) string {
	sum := sha256.Sum256([]byte(requestID + "\x00" + itemID))
	return "recall-" + hex.EncodeToString(sum[:12])
}

func recalledBy(q *followQueue, requestID string) []RecalledInput {
	if q == nil {
		return nil
	}
	var recalled []RecalledInput
	for _, id := range q.order {
		if _, ok := q.receipts[recallChangeID(requestID, id)]; ok {
			recalled = append(recalled, followUpInput(q, q.items[id]))
		}
	}
	return recalled
}

func withdrawFollowUps(q *followQueue, key QueueKey, requestID string) ([]RecalledInput, error) {
	if q == nil {
		return nil, nil
	}
	var recalled []RecalledInput
	for _, id := range slices.Clone(q.order) {
		item := q.items[id]
		if item.State != "waiting" {
			continue
		}
		change := QueueChange{QueueKey: key, RequestID: recallChangeID(requestID, id),
			ExpectedRevision: uint64(len(q.events)), Action: "withdraw", ItemID: id}
		if _, err := q.append(QueueEvent{Kind: "change", Change: &change}); err != nil {
			return nil, err
		}
		recalled = append(recalled, followUpInput(q, item))
	}
	return recalled, nil
}

func followUpInput(q *followQueue, item QueueItem) RecalledInput {
	input := RecalledInput{Source: "follow_up", RequestID: item.Request.RequestID, ItemID: item.ID,
		Text: item.Request.Prompt, Images: item.Request.Images}
	for _, event := range q.events {
		if change := event.Change; change != nil && change.Action == "add" && change.Request != nil && change.Request.RequestID == item.ID {
			input.Time = event.Time
			break
		}
	}
	return input
}
