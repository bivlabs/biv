package memory

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"reflect"
	"slices"
)

func (s *Store) ApplyForget(ctx context.Context, change Change, origin Origin, sessions *Sessions) (Entry, []Entry, int, error) {
	if err := validateChange(change, origin); err != nil {
		return Entry{}, nil, 0, err
	}
	change.Metadata = change.Metadata.clone()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return Entry{}, nil, 0, err
	}
	if err := ctx.Err(); err != nil {
		return Entry{}, nil, 0, err
	}
	entry, err := s.applyLocked(ctx, change, origin)
	if err != nil {
		return Entry{}, nil, 0, err
	}
	settled, switched, err := s.settleLocked(ctx, change.RequestID, origin, sessions)
	return entry, settled, switched, err
}

func (s *Store) SettlePresumptions(ctx context.Context, requestID string, origin Origin, sessions *Sessions) ([]Entry, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return nil, 0, err
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	return s.settleLocked(ctx, requestID, origin, sessions)
}

func (s *Store) settleLocked(ctx context.Context, requestID string, origin Origin, sessions *Sessions) ([]Entry, int, error) {
	if sessions == nil {
		return []Entry{}, 0, nil
	}
	forgotten := s.forgottenLocked()
	var keys []Key
	for key, entry := range s.latest {
		if !entry.Retracted && entry.Metadata.Typed() && entry.Metadata.Presumption != nil {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, func(a, b Key) int {
		return cmp.Or(cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.Workspace, b.Workspace), cmp.Compare(a.ID, b.ID))
	})
	settled, switched := []Entry{}, 0
	for _, key := range keys {
		current := s.latest[key]
		meta := settleForgotten(current.Metadata, forgotten, *sessions)
		if meta == nil {
			continue
		}
		digest := sha256.Sum256(fmt.Appendf(nil, "%s\n%s\n%s\n%s\n%d", requestID, key.Scope, key.Workspace, key.ID, current.Revision))
		change := Change{Key: key, RequestID: fmt.Sprintf("settle-%x", digest[:16]), ExpectedRevision: current.Revision,
			Content: meta.liveCorrectionContent(current.Content), Metadata: meta}
		if err := validateChange(change, origin); err != nil {
			return settled, switched, err
		}
		entry, err := s.applyLocked(ctx, change, origin)
		if err != nil {
			return settled, switched, err
		}
		if current.Metadata.Presumed() != entry.Metadata.Presumed() {
			switched++
		}
		settled = append(settled, entry)
	}
	return settled, switched, nil
}

func settleForgotten(meta *Metadata, forgotten []Source, sessions Sessions) *Metadata {
	var live, aside []Source
	moved := false
	for _, source := range meta.Sources {
		if OverlapsAny(forgotten, source) {
			aside, moved = append(aside, source), true
		} else {
			live = append(live, source)
		}
	}
	for _, source := range meta.SetAside {
		if OverlapsAny(forgotten, source) {
			aside = append(aside, source)
		} else {
			live, moved = append(live, source), true
		}
	}
	if !moved {
		return nil
	}
	OrderSources(live, sessions.Times)
	next := meta.clone()
	next.Sources, next.SetAside = live, aside
	next.recount(sessions)
	return next
}

func (m *Metadata) recount(sessions Sessions) {
	m.Presumption = CountPresumption(m.Sources, func(source Source) string { return sessions.Of[source] }, sessions.Times, m.Presumption)
	if m.Presumption.ConfirmedIn != "" && len(m.Presumption.Sessions) >= PresumptionSessions && m.State != "unresolved" && !m.ExpiryUnknown {
		m.State = "active"
		return
	}
	m.Presumption.ConfirmedIn = ""
	if m.State == "active" {
		m.State = "held"
	}
}

func carrySetAside(current Entry, change Change) Change {
	if change.Retract || change.Metadata == nil || change.Metadata.Presumption == nil || change.Metadata.SetAside != nil ||
		current.Metadata == nil || len(current.Metadata.SetAside) == 0 {
		return change
	}
	aside := slices.DeleteFunc(slices.Clone(current.Metadata.SetAside), func(source Source) bool {
		return slices.Contains(change.Metadata.Sources, source)
	})
	if len(aside) > 0 {
		change.Metadata.SetAside = aside
	}
	return change
}

func scrubPresumption(wire map[string]any, meta *Metadata, quotes, aside []string, erased []Source, sessions Sessions) (map[string][]int, *Metadata) {
	if meta.Presumption == nil {
		return nil, nil
	}
	next := meta.clone()
	removed := map[string][]int{}
	keep := func(member string, list []Source, quotes []string) []Source {
		elements, _ := wire[member].([]any)
		var kept []Source
		var keptElements []any
		for i, source := range list {
			if quotes[i] != source.Quote || OverlapsAny(erased, source) {
				removed[member] = append(removed[member], i)
				continue
			}
			kept = append(kept, source)
			if i < len(elements) {
				keptElements = append(keptElements, elements[i])
			}
		}
		switch {
		case len(kept) == len(list):
		case len(keptElements) == 0 && member == "set_aside":
			delete(wire, member)
		case len(keptElements) == 0:
			wire[member] = []any{}
		default:
			wire[member] = keptElements
		}
		return kept
	}
	next.Sources, next.SetAside = keep("sources", meta.Sources, quotes), keep("set_aside", meta.SetAside, aside)
	if len(removed) == 0 {
		return nil, nil
	}
	next.recount(sessions)
	wire["presumption"], wire["state"] = next.Presumption, next.State
	return removed, next
}

func carryProject(latest map[Key]Entry, change Change) Change {
	if current, exists := latest[change.Key]; exists && !change.Metadata.Typed() {
		change.Project = current.project
	}
	return change
}

func checkNoteProject(current Entry, exists bool, change Change) error {
	if change.Metadata.Typed() {
		return nil
	}
	if exists && change.Project != current.project {
		return fmt.Errorf("%w: an untyped note keeps its project", ErrInvalid)
	}
	if change.Metadata == nil {
		return nil
	}
	for _, source := range change.Metadata.Sources {
		if source.Project != "" && source.Project != change.Project {
			return fmt.Errorf("%w: a note's source carries only the note's project", ErrInvalid)
		}
	}
	return nil
}

func sameRequest(committed, change Change) bool {
	committed.Project = change.Project
	if change.Metadata != nil && change.Metadata.SetAside == nil && committed.Metadata != nil && committed.Metadata.SetAside != nil {
		committed.Metadata = committed.Metadata.clone()
		committed.Metadata.SetAside = nil
	}
	return reflect.DeepEqual(committed, change)
}
