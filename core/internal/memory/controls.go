package memory

import (
	"context"
	"fmt"
	"time"
)

func (s *Store) HasControls() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return false, err
	}
	return len(s.controls) != 0, nil
}

func (s *Store) Control(key ControlKey) (ControlSnapshot, error) {
	if err := key.Validate(); err != nil {
		return ControlSnapshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return ControlSnapshot{}, err
	}
	if record, found := s.controls[key]; found {
		return record.controlSnapshot(), nil
	}
	return ControlSnapshot{Receipt: ControlReceipt{ControlState: ControlState{ControlKey: key,
		Mode: MemoryOn, Observed: "default"}}}, nil
}

func (s *Store) ControlReceipt(change ControlChange) (ControlReceipt, bool, error) {
	if err := change.Validate(); err != nil {
		return ControlReceipt{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return ControlReceipt{}, false, err
	}
	record, found := s.controlReceipts[controlReceiptKey{change.ControlKey, change.RequestID}]
	if !found {
		return ControlReceipt{}, false, nil
	}
	if record.Control.Change != change {
		return ControlReceipt{}, true, ErrConflict
	}
	return record.controlSnapshot().Receipt, true, nil
}

func (s *Store) ApplyControl(ctx context.Context, control ControlRecord) (ControlReceipt, error) {
	if err := control.validate(); err != nil {
		return ControlReceipt{}, err
	}
	control = *control.clone()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return ControlReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return ControlReceipt{}, err
	}
	key := controlReceiptKey{control.Change.ControlKey, control.Change.RequestID}
	if previous, found := s.controlReceipts[key]; found {
		if previous.Control.Change != control.Change {
			return ControlReceipt{}, ErrConflict
		}
		return previous.controlSnapshot().Receipt, nil
	}
	if err := s.checkControl(control); err != nil {
		return ControlReceipt{}, err
	}
	record := Record{Revision: uint64(len(s.records) + 1), Time: time.Now().UTC(), Control: &control}
	if err := s.appendRecord(ctx, record); err != nil {
		return ControlReceipt{}, err
	}
	return record.controlSnapshot().Receipt, nil
}

func (s *Store) checkControl(control ControlRecord) error {
	if err := control.validate(); err != nil {
		return err
	}
	previous := s.controls[control.Change.ControlKey]
	if previous.Revision != control.Change.ExpectedRevision {
		return ErrConflict
	}
	if previous.Control == nil {
		return nil
	}
	cutoffs := make(map[cutoffKey]uint64, len(control.Cutoffs))
	for _, cutoff := range control.Cutoffs {
		cutoffs[cutoffKey{cutoff.RunID, cutoff.Unknown}] = cutoff.Through
	}
	for _, cutoff := range previous.Control.Cutoffs {
		if cutoffs[cutoffKey{cutoff.RunID, cutoff.Unknown}] < cutoff.Through {
			return fmt.Errorf("%w: memory source exclusions cannot be removed", ErrInvalid)
		}
	}
	inputs := make(map[ExcludedInput]bool, len(control.Inputs))
	for _, input := range control.Inputs {
		inputs[input] = true
	}
	for _, input := range previous.Control.Inputs {
		if !inputs[input] {
			return fmt.Errorf("%w: memory input exclusions cannot be removed", ErrInvalid)
		}
	}
	return nil
}

func (s *Store) checkControlRecord(record Record) error {
	if record.Change != (Change{}) || record.Origin != (Origin{}) || record.Redacted != nil {
		return fmt.Errorf("%w: a memory control is not a note record", ErrInvalid)
	}
	control := record.Control
	if err := s.checkControl(*control); err != nil {
		return err
	}
	if _, found := s.controlReceipts[controlReceiptKey{control.Change.ControlKey, control.Change.RequestID}]; found {
		return fmt.Errorf("%w: repeated committed memory control receipt", ErrInvalid)
	}
	return nil
}
