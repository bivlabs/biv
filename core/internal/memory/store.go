package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

type Store struct {
	mu                    sync.Mutex
	log                   recordLog
	records               []Record
	latest                map[Key]Entry
	receipts              map[receiptKey]Record
	projects              map[string]string
	controls              map[ControlKey]Record
	controlReceipts       map[controlReceiptKey]Record
	applicability         map[string]Record
	applicabilityReceipts map[string]Record
	size                  int64
	closed                bool
	broken                error
	purgeErr              error
}

func (store *Store) replayRecord(line []byte, size int) error {
	var record Record
	if err := json.Unmarshal(line, &record); err != nil {
		return fmt.Errorf("decode committed memory record: %w", err)
	}
	if record.Revision != uint64(len(store.records)+1) || record.Time.IsZero() {
		return fmt.Errorf("%w: invalid memory sequence or timestamp", ErrInvalid)
	}
	if record.Applicability != nil {
		if err := store.checkApplicabilityRecord(record); err != nil {
			return err
		}
	} else if record.Control != nil {
		if err := store.checkControlRecord(record); err != nil {
			return err
		}
	} else {
		if err := validateChange(record.Change, record.Origin); err != nil {
			return err
		}
		if _, exists := store.receipts[receipt(record.Change, record.Origin)]; exists {
			return fmt.Errorf("%w: repeated committed memory receipt", ErrInvalid)
		}
		if err := store.checkRevision(record.Change); err != nil {
			return err
		}
	}
	store.accept(record, size)
	return nil
}

func (s *Store) Apply(ctx context.Context, change Change, origin Origin) (Entry, error) {
	if err := validateChange(change, origin); err != nil {
		return Entry{}, err
	}
	change.Metadata = change.Metadata.clone()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return Entry{}, err
	}
	if err := ctx.Err(); err != nil {
		return Entry{}, err
	}
	return s.applyLocked(ctx, change, origin)
}

func (s *Store) applyLocked(ctx context.Context, change Change, origin Origin) (Entry, error) {
	if previous, exists := s.receipts[receipt(change, origin)]; exists {
		if !sameRequest(previous.Change, change) {
			return Entry{}, ErrConflict
		}
		return previous.entry(), nil
	}
	change = carryProject(s.latest, carrySetAside(s.latest[change.Key], change))
	if err := s.checkRevision(change); err != nil {
		return Entry{}, err
	}
	record := Record{Revision: uint64(len(s.records) + 1), Change: change, Origin: origin, Time: time.Now().UTC()}
	if err := s.appendRecord(ctx, record); err != nil {
		return Entry{}, err
	}
	return record.entry(), nil
}

func (s *Store) Receipt(ctx context.Context, change Change, origin Origin) (Entry, bool, error) {
	if err := validateChange(change, origin); err != nil {
		return Entry{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return Entry{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return Entry{}, false, err
	}
	record, found := s.receipts[receipt(change, origin)]
	if !found {
		return Entry{}, false, nil
	}
	if !sameRequest(record.Change, change) || origin.Kind == "goal_policy" && record.Origin != origin {
		return Entry{}, true, ErrConflict
	}
	return record.entry(), true, nil
}

func (s *Store) checkRevision(change Change) error {
	current, exists := s.latest[change.Key]
	if current.Erased {
		return fmt.Errorf("%w: an erased record is final", ErrConflict)
	}
	if current.Revision != change.ExpectedRevision {
		return ErrConflict
	}
	if current.Metadata != nil && change.Metadata == nil {
		return fmt.Errorf("%w: sourced memory changes must retain source metadata", ErrInvalid)
	}
	if current.Metadata.Typed() && (!change.Metadata.Typed() || change.Metadata.Type != current.Metadata.Type ||
		change.Metadata.UID != current.Metadata.UID || change.Metadata.Project != current.Metadata.Project) {
		return fmt.Errorf("%w: a typed record keeps its type, uid and project", ErrInvalid)
	}
	if err := checkNoteProject(current, exists, change); err != nil {
		return err
	}
	if !exists && change.Retract && (!change.Metadata.Typed() || change.Metadata.Type != MarkType) {
		return ErrNotFound
	}
	if !exists && len(s.latest) >= maxEntries {
		return fmt.Errorf("%w: memory entry limit reached", ErrConflict)
	}
	return nil
}

func (s *Store) accept(record Record, size int) {
	s.records = append(s.records, record)
	s.size += int64(size)
	if record.Applicability != nil {
		s.applicability[record.Applicability.ID] = record
		s.applicabilityReceipts[record.Applicability.RequestID] = record
		return
	}
	if record.Control != nil {
		change := record.Control.Change
		s.controls[change.ControlKey] = record
		s.controlReceipts[controlReceiptKey{change.ControlKey, change.RequestID}] = record
		return
	}
	s.latest[record.Change.Key] = record.entry()
	s.receipts[receipt(record.Change, record.Origin)] = record
	if meta := record.Change.Metadata; meta.Typed() && record.Change.Scope == "workspace" && s.projects[record.Change.Workspace] == "" {
		s.projects[record.Change.Workspace] = meta.Project
	}
}

func (s *Store) ProjectFor(workspace string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return "", err
	}
	return s.projects[workspace], nil
}

func (s *Store) Committed(origin Origin, requestID string) (Entry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return Entry{}, false, err
	}
	record, found := s.receipts[receiptKey{origin.Kind, origin.RunID, requestID}]
	if !found || record.Origin != origin {
		return Entry{}, false, nil
	}
	return record.entry(), true, nil
}

func (s *Store) available() error {
	if s.closed || s.broken != nil || s.purgeErr != nil {
		return errors.Join(ErrClosed, s.broken, s.purgeErr)
	}
	return nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return s.log.Close()
}
