package core

import (
	"fmt"
	"slices"
)

func (q *followQueue) apply(event QueueEvent) error {
	if event.Version != 1 || event.Key != q.key || event.Key.Validate() != nil ||
		event.Revision != uint64(len(q.events)+1) {
		return fmt.Errorf("%w: queue scope, version or revision gap", ErrInvalid)
	}
	switch event.Kind {
	case "change":
		c := event.Change
		if c == nil || c.Validate() != nil || c.QueueKey != q.key || c.ExpectedRevision+1 != event.Revision {
			return fmt.Errorf("%w: invalid queue mutation receipt", ErrInvalid)
		}
		if _, exists := q.receipts[c.RequestID]; exists {
			return fmt.Errorf("%w: duplicate committed queue mutation", ErrInvalid)
		}
		if c.Request != nil {
			if _, err := ParseRequest(*c.Request); err != nil || c.Request.Workspace != q.key.Workspace ||
				c.Request.SessionID != q.key.SessionID || c.Request.Fork != nil {
				return fmt.Errorf("%w: invalid queued run request", ErrInvalid)
			}
		}
		switch c.Action {
		case "add":
			if _, exists := q.items[c.Request.RequestID]; exists {
				return fmt.Errorf("%w: duplicate queue entry", ErrInvalid)
			}
			item := QueueItem{ID: c.Request.RequestID, Request: *c.Request, State: "waiting"}
			q.items[item.ID] = item
			q.order = append(q.order, item.ID)
			q.consumedDraft = max(q.consumedDraft, c.DraftRevision)
		case "edit", "withdraw", "move":
			item, found := q.items[c.ItemID]
			if !found || item.State != "waiting" {
				return fmt.Errorf("%w: queue mutation targeted a frozen or absent entry", ErrInvalid)
			}
			switch c.Action {
			case "edit":
				item.Request, item.Error = *c.Request, ""
				q.items[item.ID] = item
			case "withdraw":
				item.State, item.Error = "withdrawn", ""
				q.items[item.ID] = item
			case "move":
				from := slices.Index(q.order, item.ID)
				q.order = slices.Delete(q.order, from, from+1)
				before := len(q.order)
				if c.BeforeID != "" {
					before = slices.Index(q.order, c.BeforeID)
					target, ok := q.items[c.BeforeID]
					if before < 0 || !ok || target.State != "waiting" {
						return fmt.Errorf("%w: invalid queue move target", ErrInvalid)
					}
				}
				q.order = slices.Insert(q.order, before, item.ID)
			}
		case "abandon":
			item, found := q.items[c.ItemID]
			if !found || item.State != "admitted" && item.State != "running" || event.Policy == nil {
				return fmt.Errorf("%w: queue abandon targeted an entry that was not admitted", ErrInvalid)
			}
			item.State = "abandoned"
			q.items[item.ID] = item
		case "pause", "resume":
			if event.Policy == nil {
				return fmt.Errorf("%w: queue policy receipt is missing", ErrInvalid)
			}
		}
		q.receipts[c.RequestID] = len(q.events)
	case "progress":
		p := event.Progress
		if p == nil {
			return ErrInvalid
		}
		item, found := q.items[p.ItemID]
		if !found {
			return fmt.Errorf("%w: queue progress has no entry", ErrInvalid)
		}
		switch p.State {
		case "waiting", "submitting":
			if p.RunID != "" || p.Sequence != 0 {
				return ErrInvalid
			}
		case "admitted", "running", "completed", "failed", "cancelled", "interrupted":
			if !safeID.MatchString(string(p.RunID)) || p.Sequence == 0 {
				return ErrInvalid
			}
		default:
			return fmt.Errorf("%w: invalid queue progress state", ErrInvalid)
		}
		item.State, item.RunID, item.Sequence, item.Error = p.State, p.RunID, p.Sequence, p.Error
		q.items[item.ID] = item
	case "hold":
		if event.Hold == nil && event.Policy == nil {
			return ErrInvalid
		}
	default:
		return fmt.Errorf("%w: unknown queue event kind", ErrInvalid)
	}
	if event.Policy != nil {
		if !safeID.MatchString(string(event.Policy.AfterRunID)) ||
			event.Policy.ResumeFailure != "" && event.Policy.ResumeFailure != event.Policy.AfterRunID {
			return fmt.Errorf("%w: invalid queue predecessor policy", ErrInvalid)
		}
		q.policy = *event.Policy
	}
	if event.Hold != nil {
		q.hold = *event.Hold
	}
	return nil
}

func (q *followQueue) unsettled() bool {
	for _, item := range q.items {
		if item.State == "waiting" || item.State == "submitting" || item.State == "admitted" || item.State == "running" {
			return true
		}
	}
	return false
}
