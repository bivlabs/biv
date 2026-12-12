package protocol

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type QueueKey struct {
	Workspace string `json:"workspace"`
	SessionID string `json:"session_id"`
}

func (key QueueKey) Validate() error {
	if !filepath.IsAbs(key.Workspace) || filepath.Clean(key.Workspace) != key.Workspace ||
		len(key.Workspace) > 4096 || !utf8.ValidString(key.Workspace) || strings.ContainsRune(key.Workspace, 0) ||
		!safeID.MatchString(key.SessionID) {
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
	AfterRunID       string   `json:"after_run_id,omitempty"`
	Request          *Request `json:"request,omitempty"`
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
	if input.Request != nil {
		if err := input.Request.Validate(); err != nil {
			return err
		}
		if input.Request.SessionID != input.SessionID || input.Request.Workspace != input.Workspace || input.Request.Fork != nil {
			return fmt.Errorf("%w: queued request must keep its session and workspace", ErrInvalid)
		}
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
		return fmt.Errorf("%w: queue action must be add, edit, withdraw, move, abandon, pause or resume", ErrInvalid)
	}
	return nil
}

type QueueItem struct {
	ID       string  `json:"id"`
	Request  Request `json:"request"`
	State    string  `json:"state"`
	RunID    string  `json:"run_id,omitempty"`
	Sequence uint64  `json:"run_sequence,omitempty"`
	Error    string  `json:"error,omitempty"`
}

type QueuePolicy struct {
	AfterRunID    string `json:"after_run_id"`
	Paused        bool   `json:"paused"`
	Reason        string `json:"reason,omitempty"`
	ResumeFailure string `json:"resume_failure,omitempty"`
}

type QueueProgress struct {
	ItemID   string `json:"item_id"`
	State    string `json:"state"`
	RunID    string `json:"run_id,omitempty"`
	Sequence uint64 `json:"run_sequence,omitempty"`
	Error    string `json:"error,omitempty"`
}
