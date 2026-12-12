package decisions

import "context"

type RecoveryKind string

const (
	RecoveryPending  RecoveryKind = "pending"
	RecoveryDecided  RecoveryKind = "decided"
	RecoveryTerminal RecoveryKind = "terminal"
	RecoveryUnknown  RecoveryKind = "unknown"
	RecoveryRecorded RecoveryKind = "recorded"
)

type HoldRecovery struct {
	Kind   RecoveryKind
	Record HoldRecord
}

func (r HoldReducer) Recover(ctx context.Context, id string, evidence *HoldEffectReceipt) (HoldRecovery, error) {
	var out HoldRecovery
	err := r.Store.Transact(ctx, id, func(rec HoldRecord) (*HoldRecord, error) {
		if rec.Hold.ID == "" {
			return nil, ErrHoldNotFound
		}
		write := false
		if evidence != nil {
			if evidence.ID == "" || rec.Intent == (HoldIntent{}) || evidence.Intent != rec.Intent ||
				(rec.Result.ID != "" && rec.Result != *evidence) {
				return nil, ErrHoldConflict
			}
			if rec.Result.ID == "" {
				rec.Result = *evidence
				write = true
			}
		}
		if rec.ExpireIfDue(r.Now()) {
			write = true
		}
		switch {
		case rec.Result.ID != "":
			out.Kind = RecoveryRecorded
		case rec.Intent != (HoldIntent{}):
			out.Kind = RecoveryUnknown
		case rec.Terminal.Kind != "":
			out.Kind = RecoveryTerminal
		case rec.Decision.Outcome == HoldPending:
			out.Kind = RecoveryPending
		default:
			out.Kind = RecoveryDecided
		}
		out.Record = rec
		if write {
			return &rec, nil
		}
		return nil, nil
	})
	if err != nil {
		return HoldRecovery{}, err
	}
	return out, nil
}
