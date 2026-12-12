package protocol

import (
	"encoding/json"
	"fmt"
	"time"
)

func validQueuePolicy(p QueuePolicy) bool {
	return ValidateID(p.AfterRunID) == nil && (p.ResumeFailure == "" || p.ResumeFailure == p.AfterRunID)
}

func validQueueProgress(p QueueProgress) bool {
	if ValidateID(p.ItemID) != nil {
		return false
	}
	switch p.State {
	case "waiting", "submitting", "withdrawn":
		return p.RunID == "" && p.Sequence == 0
	case "admitted", "running", "completed", "failed", "cancelled", "interrupted":
		return ValidateID(p.RunID) == nil && p.Sequence > 0
	case "abandoned":
		return ValidateID(p.RunID) == nil
	}
	return false
}

type QueueEvent struct {
	Version  int            `json:"version"`
	Revision uint64         `json:"revision"`
	Time     time.Time      `json:"time"`
	Key      QueueKey       `json:"key"`
	Kind     string         `json:"kind"`
	Change   *QueueChange   `json:"change,omitempty"`
	Progress *QueueProgress `json:"progress,omitempty"`
	Policy   *QueuePolicy   `json:"policy,omitempty"`
	Hold     *string        `json:"hold,omitempty"`
	raw      json.RawMessage
}

func (e *QueueEvent) UnmarshalJSON(data []byte) error {
	type fields QueueEvent
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: queue event: %v", ErrProtocol, err)
	}
	if value.Version != 1 || value.Revision == 0 || value.Time.IsZero() || value.Key.Validate() != nil ||
		value.Policy != nil && !validQueuePolicy(*value.Policy) {
		return fmt.Errorf("%w: invalid queue event identity", ErrProtocol)
	}
	switch value.Kind {
	case "change":
		if value.Change == nil || value.Change.Validate() != nil || value.Change.QueueKey != value.Key ||
			value.Change.ExpectedRevision != value.Revision-1 || value.Progress != nil {
			return fmt.Errorf("%w: invalid queue mutation receipt", ErrProtocol)
		}
	case "progress":
		if value.Progress == nil || !validQueueProgress(*value.Progress) || value.Change != nil {
			return fmt.Errorf("%w: invalid queue progress", ErrProtocol)
		}
	case "hold":
		if value.Change != nil || value.Progress != nil || value.Hold == nil && value.Policy == nil {
			return fmt.Errorf("%w: invalid queue hold", ErrProtocol)
		}
	default:
	}
	*e = QueueEvent(value)
	e.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (e QueueEvent) MarshalJSON() ([]byte, error) {
	if len(e.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original queue event", ErrProtocol)
	}
	return e.raw, nil
}

type QueueView struct {
	QueueKey
	Revision              uint64      `json:"revision"`
	HeadRunID             string      `json:"head_run_id"`
	Policy                QueuePolicy `json:"policy"`
	Hold                  string      `json:"hold,omitempty"`
	Problem               string      `json:"problem,omitempty"`
	Items                 []QueueItem `json:"items"`
	OmittedItems          int         `json:"omitted_items,omitempty"`
	ConsumedDraftRevision uint64      `json:"consumed_draft_revision,omitempty"`
	raw                   json.RawMessage
}

func (q *QueueView) UnmarshalJSON(data []byte) error {
	type fields QueueView
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: queue snapshot: %v", ErrProtocol, err)
	}
	if value.QueueKey.Validate() != nil || ValidateID(value.HeadRunID) != nil ||
		!validQueuePolicy(value.Policy) || value.OmittedItems < 0 || len(value.Items) > 48 {
		return fmt.Errorf("%w: invalid queue snapshot identity", ErrProtocol)
	}
	seen := map[string]bool{}
	active := 0
	for _, item := range value.Items {
		if !validQueueProgress(QueueProgress{ItemID: item.ID, State: item.State, RunID: item.RunID, Sequence: item.Sequence}) ||
			seen[item.ID] || item.Request.Validate() != nil || item.Request.SessionID != value.SessionID ||
			item.Request.Workspace != value.Workspace || item.Request.Fork != nil {
			return fmt.Errorf("%w: invalid or duplicate queued request", ErrProtocol)
		}
		seen[item.ID] = true
		if item.State == "submitting" || item.State == "admitted" || item.State == "running" {
			active++
		}
	}
	if active > 1 || value.Revision == 0 && (len(value.Items) != 0 || value.ConsumedDraftRevision != 0) {
		return fmt.Errorf("%w: invalid queue execution state", ErrProtocol)
	}
	*q = QueueView(value)
	q.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (q QueueView) MarshalJSON() ([]byte, error) {
	if len(q.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original queue snapshot", ErrProtocol)
	}
	return q.raw, nil
}
