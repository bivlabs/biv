package memory

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"slices"
	"time"
)

type ApplicabilitySnapshot struct {
	Revision  uint64
	Decisions []Record
	Entries   []Entry
}

func (s *Store) ApplicabilitySnapshot() (ApplicabilitySnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return ApplicabilitySnapshot{}, err
	}
	snapshot := ApplicabilitySnapshot{Revision: uint64(len(s.records)),
		Decisions: make([]Record, 0, len(s.applicability)), Entries: make([]Entry, 0, len(s.latest))}
	for _, record := range s.applicability {
		snapshot.Decisions = append(snapshot.Decisions, record.clone())
	}
	slices.SortFunc(snapshot.Decisions, func(a, b Record) int {
		return cmp.Compare(a.Applicability.ID, b.Applicability.ID)
	})
	for _, entry := range s.latest {
		entry.Metadata = entry.Metadata.clone()
		snapshot.Entries = append(snapshot.Entries, entry)
	}
	slices.SortFunc(snapshot.Entries, func(a, b Entry) int {
		if order := cmp.Compare(a.Workspace, b.Workspace); order != 0 {
			return order
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return snapshot, nil
}

func (s *Store) ApplicabilityReceipt(requestID string) (Record, bool, error) {
	if !safeID.MatchString(requestID) {
		return Record{}, false, fmt.Errorf("%w: invalid applicability request ID", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return Record{}, false, err
	}
	record, found := s.applicabilityReceipts[requestID]
	return record.clone(), found, nil
}

func (s *Store) ApplyApplicability(ctx context.Context, change ApplicabilityRecord) (Record, error) {
	if err := change.validate(); err != nil {
		return Record{}, err
	}
	change = *change.clone()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return Record{}, err
	}
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if previous, found := s.applicabilityReceipts[change.RequestID]; found {
		if !reflect.DeepEqual(previous.Applicability, &change) {
			return Record{}, ErrConflict
		}
		return previous.clone(), nil
	}
	if err := s.checkApplicability(change); err != nil {
		return Record{}, err
	}
	record := Record{Revision: uint64(len(s.records) + 1), Time: time.Now().UTC(), Applicability: &change}
	if err := s.appendRecord(ctx, record); err != nil {
		return Record{}, err
	}
	return record.clone(), nil
}

func (s *Store) checkApplicability(change ApplicabilityRecord) error {
	for _, basis := range change.Evidence {
		if basis.NoteRevision > uint64(len(s.records)) {
			return fmt.Errorf("%w: applicability evidence precedes its decision", ErrInvalid)
		}
	}
	previous, exists := s.applicability[change.ID]
	if previous.Revision != change.ExpectedRevision {
		return ErrConflict
	}
	switch change.Action {
	case "withdraw":
		if !exists || previous.Applicability.State() != "active" ||
			change.Basis != previous.Applicability.Basis ||
			!reflect.DeepEqual(change.Evidence, previous.Applicability.Evidence) ||
			!reflect.DeepEqual(change.ExpiresAt, previous.Applicability.ExpiresAt) {
			return fmt.Errorf("%w: withdrawal keeps the previous active decision's basis", ErrConflict)
		}
	case "dismiss":
		if exists {
			return fmt.Errorf("%w: only a new candidate can be dismissed", ErrConflict)
		}
	}
	return nil
}

func (s *Store) checkApplicabilityRecord(record Record) error {
	if record.Change != (Change{}) || record.Origin != (Origin{}) || record.Control != nil || record.Redacted != nil {
		return fmt.Errorf("%w: applicability cannot be mixed with another memory record", ErrInvalid)
	}
	if err := record.Applicability.validate(); err != nil {
		return err
	}
	if _, found := s.applicabilityReceipts[record.Applicability.RequestID]; found {
		return fmt.Errorf("%w: repeated committed applicability receipt", ErrInvalid)
	}
	return s.checkApplicability(*record.Applicability)
}

func (s *Store) ApplicabilityInvalidated() ([]Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return nil, err
	}
	histories := map[Key][]Record{}
	sources, seen := []Source{}, map[Source]bool{}
	for _, record := range s.records {
		if record.Control != nil || record.Applicability != nil {
			continue
		}
		key := record.Change.Key
		histories[key] = append(histories[key], record)
		history := histories[key]
		meta := record.Change.Metadata
		forgotten := record.Change.Retract && meta != nil && meta.Forgotten
		if !forgotten && !contradictsPrevious(history) {
			continue
		}
		for _, prior := range history {
			meta := prior.Change.Metadata
			if meta == nil || !forgotten && meta.Presumption == nil && !meta.SelfLesson() {
				continue
			}
			for _, source := range meta.Sources {
				if !seen[source] {
					seen[source] = true
					sources = append(sources, source)
				}
			}
		}
	}
	return sources, nil
}
