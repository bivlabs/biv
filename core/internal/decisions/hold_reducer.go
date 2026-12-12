package decisions

import (
	"context"
	"time"

	"github.com/bivlabs/biv/core/internal/runstate"
)

type CheckPairing func(context.Context, Hold) (string, error)

func authorized(ctx context.Context, rec HoldRecord, ref HoldRef, check CheckPairing) error {
	switch {
	case rec.Hold.ID == "":
		return ErrHoldNotFound
	case rec.Hold.HoldRef != ref || check == nil:
		return ErrHoldConflict
	default:
		pairing, err := check(ctx, rec.Hold)
		if err != nil {
			return err
		}
		if pairing == "" || pairing != rec.Hold.Pairing {
			return ErrHoldConflict
		}
		return nil
	}
}

type DecisionRead struct {
	Receipt HoldDecision
	Replay  bool
}

func (r HoldReducer) Decide(ctx context.Context, d HoldDecision, check CheckPairing) (DecisionRead, error) {
	var read DecisionRead
	if d.Key == "" {
		return read, runstate.ErrInvalid
	}
	err := r.Store.Transact(ctx, d.ID, func(rec HoldRecord) (*HoldRecord, error) {
		if err := authorized(ctx, rec, d.HoldRef, check); err != nil {
			return nil, err
		}
		if rec.Decision.Outcome != HoldPending {
			if rec.Decision != d {
				return nil, ErrHoldConflict
			}
			read = DecisionRead{Receipt: rec.Decision, Replay: true}
			return nil, nil
		}
		if err := rec.DecidePending(r.Now(), d); err != nil {
			return nil, err
		}
		if rec.Decision == d {
			read.Receipt = d
		}
		return &rec, nil
	})
	if err != nil {
		return DecisionRead{}, err
	}
	if read.Receipt.Key == "" {
		return DecisionRead{}, ErrHoldConflict
	}
	return read, nil
}

func (r HoldReducer) Begin(ctx context.Context, ref HoldRef, check CheckPairing) (HoldIntent, error) {
	var intent HoldIntent
	err := r.Store.Transact(ctx, ref.ID, func(rec HoldRecord) (*HoldRecord, error) {
		if err := authorized(ctx, rec, ref, check); err != nil {
			return nil, err
		}
		if rec.Terminal.Kind != "" || rec.Intent != (HoldIntent{}) ||
			(rec.Decision.Outcome != HoldAnswered && rec.Decision.Outcome != HoldApproved) {
			return nil, ErrHoldConflict
		}
		intent = HoldIntent{ref, rec.Decision.Key}
		rec.Intent = intent
		return &rec, nil
	})
	if err != nil {
		return HoldIntent{}, err
	}
	return intent, nil
}

func (rec *HoldRecord) DecidePending(now time.Time, d HoldDecision) error {
	if rec.Decision.Outcome != HoldPending || rec.Hold.HoldRef != d.HoldRef || d.Key == "" {
		return ErrHoldConflict
	}
	if rec.ExpireIfDue(now) {
		return nil
	}
	switch {
	case rec.Hold.Kind == RequiredQuestion && d.Outcome == HoldAnswered && d.Content != "":
	case rec.Hold.Kind == ApprovalHold && d.Outcome == HoldApproved:
	case rec.Hold.Kind == ApprovalHold && d.Outcome == HoldDenied:
		rec.Terminal = HoldTerminal{TerminalDenied, Refused}
	default:
		return ErrHoldConflict
	}
	rec.Decision = d
	return nil
}

func (rec *HoldRecord) ExpireIfDue(now time.Time) bool {
	if rec.Decision.Outcome != HoldPending || now.Before(rec.Hold.Deadline) {
		return false
	}
	rec.expire()
	return true
}

func (rec *HoldRecord) expire() {
	rec.Decision.Outcome = HoldExpired
	if rec.Hold.Kind == ApprovalHold {
		rec.Terminal = HoldTerminal{TerminalDenied, ApprovalExpired}
	} else {
		rec.Terminal = HoldTerminal{TerminalLimit, QuestionExpired}
	}
}

func (rec *HoldRecord) RevokePending(now time.Time, stopped bool) bool {
	if rec.Decision.Outcome != HoldPending {
		return false
	}
	if !stopped || !now.Before(rec.Hold.Deadline) {
		rec.expire()
	} else {
		rec.Decision.Outcome = HoldDenied
		rec.Terminal = HoldTerminal{TerminalCancelled, Cancelled}
	}
	return true
}

func (r HoldReducer) Cancel(ctx context.Context, ref HoldRef) error {
	expired := false
	err := r.Store.Transact(ctx, ref.ID, func(rec HoldRecord) (*HoldRecord, error) {
		if rec.Hold.ID == "" {
			return nil, ErrHoldNotFound
		}
		if rec.Hold.HoldRef != ref || rec.Terminal.Kind != "" || rec.Result.ID != "" {
			return nil, ErrHoldConflict
		}
		if rec.RevokePending(r.Now(), true) {
			expired = rec.Decision.Outcome == HoldExpired
		} else {
			rec.Terminal = HoldTerminal{TerminalCancelled, Cancelled}
		}
		return &rec, nil
	})
	if err == nil && expired {
		return ErrHoldConflict
	}
	return err
}
