package memory

import "context"

type Ledger interface {
	ApplicabilityInvalidated() ([]Source, error)
	ApplicabilityReceipt(requestID string) (Record, bool, error)
	ApplicabilitySnapshot() (ApplicabilitySnapshot, error)
	Apply(ctx context.Context, change Change, origin Origin) (Entry, error)
	ApplyForget(ctx context.Context, change Change, origin Origin, sessions *Sessions) (Entry, []Entry, int, error)
	ApplyApplicability(ctx context.Context, change ApplicabilityRecord) (Record, error)
	ApplyControl(ctx context.Context, control ControlRecord) (ControlReceipt, error)
	Close() error
	Committed(origin Origin, requestID string) (Entry, bool, error)
	Contradicted() ([]Source, error)
	Control(key ControlKey) (ControlSnapshot, error)
	ControlReceipt(change ControlChange) (ControlReceipt, bool, error)
	Erase(ctx context.Context, request EraseRequest) ([]Entry, error)
	Forgotten() ([]Source, error)
	Get(key Key) (Entry, error)
	HasControls() (bool, error)
	History(key Key) ([]Record, error)
	ProjectFor(workspace string) (string, error)
	ProjectKey(key Key, project string) Key
	Receipt(ctx context.Context, change Change, origin Origin) (Entry, bool, error)
	Records() ([]Record, error)
	Search(query Query) (Snapshot, error)
	SettlePresumptions(ctx context.Context, requestID string, origin Origin, sessions *Sessions) ([]Entry, int, error)
}

var _ Ledger = (*Store)(nil)
