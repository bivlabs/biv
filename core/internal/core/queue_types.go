package core

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

type QueueKey struct {
	Workspace string    `json:"workspace"`
	SessionID SessionID `json:"session_id"`
}

func (key QueueKey) Validate() error {
	if !filepath.IsAbs(key.Workspace) || filepath.Clean(key.Workspace) != key.Workspace ||
		len(key.Workspace) > 4096 || !utf8.ValidString(key.Workspace) || strings.ContainsRune(key.Workspace, 0) ||
		!safeID.MatchString(string(key.SessionID)) {
		return fmt.Errorf("%w: queue needs an existing session and canonical absolute workspace", ErrInvalid)
	}
	return nil
}

type QueueChange struct {
	QueueKey
	RequestID        string   `json:"request_id"`
	ExpectedRevision uint64   `json:"expected_revision"`
	DraftRevision    uint64   `json:"draft_revision,omitempty"`
	Action           string   `json:"action"`
	ItemID           string   `json:"item_id,omitempty"`
	BeforeID         string   `json:"before_id,omitempty"`
	AfterRunID       RunID    `json:"after_run_id,omitempty"`
	Request          *Request `json:"request,omitempty"`
	Reason           string   `json:"reason,omitempty"`
}

func (input QueueChange) Validate() error {
	if err := input.QueueKey.Validate(); err != nil {
		return err
	}
	if !safeID.MatchString(input.RequestID) {
		return ErrInvalid
	}
	if input.DraftRevision != 0 && input.Action != "add" {
		return ErrInvalid
	}
	if input.Reason != "" && (input.Action != "pause" || len(input.Reason) > 4096 ||
		!utf8.ValidString(input.Reason) || strings.ContainsRune(input.Reason, 0)) {
		return ErrInvalid
	}
	switch input.Action {
	case "add":
		if input.Request == nil || input.ItemID != "" || input.BeforeID != "" || !safeID.MatchString(string(input.AfterRunID)) {
			return ErrInvalid
		}
	case "edit":
		if input.Request == nil || !safeID.MatchString(input.ItemID) || input.BeforeID != "" || input.AfterRunID != "" {
			return ErrInvalid
		}
	case "withdraw", "move":
		if input.Request != nil || !safeID.MatchString(input.ItemID) || input.AfterRunID != "" ||
			input.Action == "withdraw" && input.BeforeID != "" ||
			input.BeforeID != "" && !safeID.MatchString(input.BeforeID) {
			return ErrInvalid
		}
	case "abandon":
		if input.Request != nil || !safeID.MatchString(input.ItemID) || input.BeforeID != "" || input.AfterRunID != "" {
			return ErrInvalid
		}
	case "pause":
		if input.Request != nil || input.ItemID != "" || input.BeforeID != "" || input.AfterRunID != "" {
			return ErrInvalid
		}
	case "resume":
		if input.Request != nil || input.ItemID != "" || input.BeforeID != "" || !safeID.MatchString(string(input.AfterRunID)) {
			return ErrInvalid
		}
	default:
		return fmt.Errorf("%w: queue action must be add, edit, withdraw, move, pause, resume or abandon", ErrInvalid)
	}
	return nil
}

type QueueItem struct {
	ID       string  `json:"id"`
	Request  Request `json:"request"`
	State    string  `json:"state"`
	RunID    RunID   `json:"run_id,omitempty"`
	Sequence uint64  `json:"run_sequence,omitempty"`
	Error    string  `json:"error,omitempty"`
}

type QueuePolicy struct {
	AfterRunID    RunID  `json:"after_run_id"`
	Paused        bool   `json:"paused"`
	Reason        string `json:"reason,omitempty"`
	ResumeFailure RunID  `json:"resume_failure,omitempty"`
}

type QueueProgress struct {
	ItemID   string `json:"item_id"`
	State    string `json:"state"`
	RunID    RunID  `json:"run_id,omitempty"`
	Sequence uint64 `json:"run_sequence,omitempty"`
	Error    string `json:"error,omitempty"`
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
		return err
	}
	*e = QueueEvent(value)
	e.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (e QueueEvent) MarshalJSON() ([]byte, error) {
	if len(e.raw) != 0 {
		return e.raw, nil
	}
	type fields QueueEvent
	return json.Marshal(fields(e))
}

type QueueView struct {
	QueueKey
	Revision              uint64      `json:"revision"`
	HeadRunID             RunID       `json:"head_run_id"`
	Policy                QueuePolicy `json:"policy"`
	Hold                  string      `json:"hold,omitempty"`
	Problem               string      `json:"problem,omitempty"`
	Items                 []QueueItem `json:"items"`
	OmittedItems          int         `json:"omitted_items,omitempty"`
	ConsumedDraftRevision uint64      `json:"consumed_draft_revision,omitempty"`
}
