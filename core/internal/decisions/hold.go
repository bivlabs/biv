package decisions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/bivlabs/biv/core/internal/runstate"
)

var (
	ErrHoldConflict = errors.New("conflicting hold transition")
	ErrHoldNotFound = errors.New("hold not found")
)

type HoldKind string
type HoldOutcome string
type TerminalKind string
type TerminalReason string

const (
	RequiredQuestion HoldKind = "required_question"
	ApprovalHold     HoldKind = "approval"

	HoldPending  HoldOutcome = "pending"
	HoldAnswered HoldOutcome = "answered"
	HoldApproved HoldOutcome = "approved"
	HoldDenied   HoldOutcome = "denied"
	HoldExpired  HoldOutcome = "expired"

	TerminalLimit     TerminalKind = "limit"
	TerminalDenied    TerminalKind = "denied"
	TerminalCancelled TerminalKind = "cancelled"

	QuestionExpired TerminalReason = "question_expired"
	ApprovalExpired TerminalReason = "approval_expired"
	Refused         TerminalReason = "refused"
	Cancelled       TerminalReason = "cancelled"
)

type HoldRef struct {
	ID       string `json:"id"`
	Sequence uint64 `json:"sequence"`
	SHA256   string `json:"sha256"`
}

type Hold struct {
	HoldRef
	Kind     HoldKind       `json:"kind"`
	Root     runstate.RunID `json:"root"`
	Thread   string         `json:"thread"`
	CallID   string         `json:"call_id"`
	Deadline time.Time      `json:"deadline"`
	Pairing  string         `json:"pairing"`
	Cursor   uint64         `json:"cursor"`
}

type HoldDecision struct {
	HoldRef
	Key     string      `json:"key"`
	Outcome HoldOutcome `json:"outcome"`
	Content string      `json:"content"`
}

type HoldTerminal struct {
	Kind   TerminalKind   `json:"kind"`
	Reason TerminalReason `json:"reason"`
}

type HoldIntent struct {
	HoldRef
	DecisionKey string `json:"decision_key"`
}

type HoldEffectReceipt struct {
	Intent HoldIntent `json:"intent"`
	ID     string     `json:"id"`
}

type HoldRecord struct {
	Hold     Hold              `json:"hold"`
	Decision HoldDecision      `json:"decision"`
	Terminal HoldTerminal      `json:"terminal"`
	Intent   HoldIntent        `json:"intent"`
	Result   HoldEffectReceipt `json:"result"`
}

type HoldStore interface {
	Transact(context.Context, string, func(HoldRecord) (*HoldRecord, error)) error
}

type HoldReducer struct {
	Store HoldStore
	Now   func() time.Time
}

func (r HoldReducer) Open(ctx context.Context, h Hold) error {
	digest, err := hex.DecodeString(h.SHA256)
	if !safeID.MatchString(h.ID) || h.Sequence == 0 || err != nil || len(digest) != sha256.Size ||
		h.Root == "" || h.Thread == "" || h.CallID == "" || h.Pairing == "" || h.Deadline.IsZero() ||
		(h.Kind != RequiredQuestion && h.Kind != ApprovalHold) {
		return runstate.ErrInvalid
	}
	h.Deadline = h.Deadline.UTC()
	return r.Store.Transact(ctx, h.ID, func(old HoldRecord) (*HoldRecord, error) {
		if old.Hold.ID != "" {
			return nil, ErrHoldConflict
		}
		return &HoldRecord{Hold: h, Decision: HoldDecision{HoldRef: h.HoldRef, Outcome: HoldPending}}, nil
	})
}
