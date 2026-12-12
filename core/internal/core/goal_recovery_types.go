package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/goals/recovery"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/policy"
)

var ErrGoalRecoveryPermission = errors.New("recovery sources are not readable")

type GoalRecoveryID string

func (id *GoalRecoveryID) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil || !safeID.MatchString(value) {
		return fmt.Errorf("%w: recovery review requires a nonempty ID", ErrInvalid)
	}
	*id = GoalRecoveryID(value)
	return nil
}

type GoalRecoveryRequest struct {
	RequestID       string `json:"request_id"`
	ExpectedControl uint64 `json:"expected_control_revision"`
	UncertainRun    RunID  `json:"uncertain_run"`
}

type GoalRecoveryAccess struct {
	Run    func(RunID) bool
	Commit func(context.Context, func() error) error
}

func (access GoalRecoveryAccess) commit(ctx context.Context, write func() error) error {
	if access.Commit != nil {
		return access.Commit(ctx, write)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return write()
}

type GoalRecoveryRef struct {
	ReviewID        string `json:"review_id"`
	ControlRevision uint64 `json:"control_revision"`
}

type GoalRecoveryTarget = recovery.Target
type GoalRecoveryFact = recovery.Fact
type GoalRecoveryLimit = recovery.Limit
type GoalRecoveryReview = recovery.Review

type goalRecoveryRecord struct {
	Request GoalRecoveryRequest `json:"request"`
	Review  GoalRecoveryReview  `json:"review"`
	Binding goalRecoveryBinding `json:"binding"`
}

type goalRecoveryBinding struct {
	Epoch     string                `json:"epoch"`
	Operation GoalOperation         `json:"operation"`
	Intent    intents.Reference     `json:"intent"`
	Policy    policy.Selection      `json:"policy"`
	Runs      []goalRecoveryRun     `json:"runs"`
	Result    GoalOperationResult   `json:"result"`
	Target    *evidence.Observation `json:"target,omitempty"`
	Files     []goalRecoveryFile    `json:"files"`
}

type goalRecoveryRun = recovery.RunCut
type goalRecoveryFile = recovery.FileFact

type goalRecoveryInvalidation struct {
	GoalRecoveryRef
	Code string `json:"code"`
}

type goalRecoveryState struct {
	sequence int
	status   string
}

type GoalRecoveryError struct {
	Code   string
	Reason string
}

func (e *GoalRecoveryError) Error() string { return e.Reason }
func (e *GoalRecoveryError) Unwrap() error { return ErrConflict }

func recoveryConflict(code, reason string) error {
	return &GoalRecoveryError{Code: code, Reason: reason}
}

type goalRecoveryPublicEvent struct {
	Version           int                  `json:"version"`
	Sequence          uint64               `json:"sequence"`
	GoalID            string               `json:"goal_id"`
	Kind              string               `json:"kind"`
	Time              time.Time            `json:"time"`
	Goal              *Goal                `json:"goal,omitempty"`
	Change            *GoalChange          `json:"change,omitempty"`
	Decision          json.RawMessage      `json:"decision,omitempty"`
	Invocation        *policy.Result       `json:"invocation,omitempty"`
	Result            *GoalOperationResult `json:"result,omitempty"`
	Spend             *GoalSpend           `json:"spend,omitempty"`
	Actor             string               `json:"actor,omitempty"`
	Human             string               `json:"human_identity,omitempty"`
	RecoveryReviewRef *GoalRecoveryRef     `json:"recovery_review_ref,omitempty"`
}

func goalEventPublicJSON(event GoalEvent) ([]byte, error) {
	reference := event.RecoveryReviewRef
	switch {
	case event.Recovery != nil:
		review := event.Recovery.Review
		reference = &GoalRecoveryRef{ReviewID: review.ReviewID, ControlRevision: review.ControlRevision}
	case event.RecoveryInvalidation != nil:
		copy := event.RecoveryInvalidation.GoalRecoveryRef
		reference = &copy
	case event.Change != nil && event.Change.RecoveryReviewID != "":
		reference = &GoalRecoveryRef{ReviewID: string(event.Change.RecoveryReviewID),
			ControlRevision: event.Change.ExpectedControl}
	}
	if reference == nil && event.Kind != "recovery_reviewed" && event.Kind != "recovery_review_invalidated" {
		return json.Marshal(event)
	}
	return json.Marshal(goalRecoveryPublicEvent{
		Version: event.Version, Sequence: event.Sequence, GoalID: event.GoalID, Kind: event.Kind, Time: event.Time,
		Goal: event.Goal, Change: event.Change, Decision: event.Decision, Invocation: event.Invocation,
		Result: event.Result, Spend: event.Spend, Actor: event.Actor, Human: event.Human,
		RecoveryReviewRef: reference,
	})
}
