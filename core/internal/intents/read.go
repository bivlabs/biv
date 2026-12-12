package intents

import (
	"context"
	"sort"
)

func (s *Store) Get(ctx context.Context, workspace, id string, revision uint64) (Record, error) {
	if !validWorkspace(workspace) || !safeID.MatchString(id) {
		return Record{}, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(ctx); err != nil {
		return Record{}, err
	}
	history := s.history[id]
	if len(history) == 0 || history[0].Change.Workspace != workspace || revision > uint64(len(history)) {
		return Record{}, ErrNotFound
	}
	if revision == 0 {
		revision = uint64(len(history))
	}
	return history[revision-1].clone(), nil
}

func (s *Store) List(ctx context.Context, workspace string) ([]Record, error) {
	if !validWorkspace(workspace) {
		return nil, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(ctx); err != nil {
		return nil, err
	}
	result := []Record{}
	for _, history := range s.history {
		record := history[len(history)-1]
		if record.Change.Workspace == workspace {
			result = append(result, record.clone())
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Change.ID < result[j].Change.ID })
	return result, nil
}
