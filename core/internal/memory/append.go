package memory

import (
	"context"
	"encoding/json"
	"errors"
)

type recordLog interface {
	replay(context.Context, *Store) error
	append(context.Context, Record) error
	replace(context.Context, []Record, []Record) error
	finishErase(context.Context) error
	Close() error
}

func openLog(ctx context.Context, log recordLog) (*Store, error) {
	s := newStore(log)
	if err := log.replay(ctx, s); err != nil {
		return nil, err
	}
	return s, nil
}

func newStore(log recordLog) *Store {
	return &Store{log: log, latest: make(map[Key]Entry), receipts: make(map[receiptKey]Record),
		projects: make(map[string]string), controls: make(map[ControlKey]Record),
		controlReceipts: make(map[controlReceiptKey]Record), applicability: make(map[string]Record),
		applicabilityReceipts: make(map[string]Record)}
}

func (s *Store) appendRecord(ctx context.Context, record Record) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	record.raw = data
	size := len(data) + 1
	if s.size+int64(size) > maxLedger {
		return ErrLimit
	}
	if err := s.log.append(ctx, record); err != nil {
		s.broken = err
		return errors.Join(ErrUncertain, err)
	}
	s.accept(record, size)
	return nil
}
