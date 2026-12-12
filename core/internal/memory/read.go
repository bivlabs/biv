package memory

import (
	"cmp"
	"fmt"
	"sort"
	"strings"
	"time"
)

func (s *Store) Get(key Key) (Entry, error) {
	if err := key.validate(); err != nil {
		return Entry{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return Entry{}, err
	}
	entry, exists := s.latest[key]
	if !exists {
		return Entry{}, ErrNotFound
	}
	entry.Metadata = entry.Metadata.clone()
	return entry, nil
}

func (s *Store) History(key Key) ([]Record, error) {
	if err := key.validate(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return nil, err
	}
	if _, exists := s.latest[key]; !exists {
		return nil, ErrNotFound
	}
	var records []Record
	for _, record := range s.records {
		if record.Change.Key == key {
			records = append(records, record.clone())
		}
	}
	return records, nil
}

func (s *Store) Search(query Query) (Snapshot, error) {
	if err := validateScope(query.Scope, query.Workspace, true); err != nil {
		return Snapshot{}, err
	}
	if query.Project != "" && (query.Workspace == "" || !ValidProject(query.Project)) {
		return Snapshot{}, fmt.Errorf("%w: a project query names a workspace and a valid project ID", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return Snapshot{}, err
	}
	result := Snapshot{Revision: uint64(len(s.records)), Entries: []Entry{}}
	at := query.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	text := strings.ToLower(query.Text)
	for _, entry := range s.latest {
		if query.Scope != "all" && query.Scope != entry.Scope ||
			entry.Scope == "workspace" && entry.Workspace != query.Workspace && !query.sameProject(entry) {
			continue
		}
		if reason := entry.RecallReason(at); reason != "" {
			result.Excluded = append(result.Excluded, Exclusion{Key: entry.Key, Revision: entry.Revision, Reason: reason})
			if reason == "retracted" && !query.IncludeRetracted || reason != "retracted" && !query.IncludeInactive {
				continue
			}
		}
		if text != "" && !strings.Contains(strings.ToLower(entry.ID+"\n"+entry.Content), text) {
			continue
		}
		entry.Metadata = entry.Metadata.clone()
		result.Entries = append(result.Entries, entry)
	}
	sort.Slice(result.Entries, func(i, j int) bool { return keyBefore(result.Entries[i].Key, result.Entries[j].Key) })
	sort.Slice(result.Excluded, func(i, j int) bool { return keyBefore(result.Excluded[i].Key, result.Excluded[j].Key) })
	return result, nil
}

func keyBefore(a, b Key) bool {
	return cmp.Or(cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.ID, b.ID), cmp.Compare(a.Workspace, b.Workspace)) < 0
}

func (query Query) sameProject(entry Entry) bool {
	return query.Project != "" && entry.Project() == query.Project
}

func (entry Entry) Project() string {
	if entry.Metadata.Typed() {
		return entry.Metadata.Project
	}
	return entry.project
}

func (s *Store) ProjectKey(key Key, project string) Key {
	if key.Scope != "workspace" || project == "" {
		return key
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, kept := s.latest[key]; kept {
		return key
	}
	found := key
	for other, entry := range s.latest {
		if other.Scope == key.Scope && other.ID == key.ID && entry.Project() == project &&
			(found == key || other.Workspace < found.Workspace) {
			found = other
		}
	}
	return found
}
