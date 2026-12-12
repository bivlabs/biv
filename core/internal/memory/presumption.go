package memory

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"time"
)

const (
	PresumptionSessions = 2
	PresumptionLifetime = 60 * 24 * time.Hour
)

var PresumptionTypes = []string{"preference", "lesson"}

var sessionName = regexp.MustCompile(`^(goal:)?[A-Za-z0-9_-]{1,80}$`)

type Presumption struct {
	Sessions    []string `json:"sessions"`
	ConfirmedIn string   `json:"confirmed_in,omitempty"`
}

func (m *Metadata) Presumed() bool {
	return m.Typed() && m.Kind == "inferred" && m.Presumption != nil && m.Presumption.ConfirmedIn != ""
}

func (m *Metadata) OwnerQuotes() []string {
	var quotes []string
	for _, source := range m.Sources {
		if source.Speaker == "owner" && source.Quote != "" {
			quotes = append(quotes, source.Quote)
		}
	}
	return quotes
}

func (m *Metadata) AllSources() []Source { return slices.Concat(m.Sources, m.SetAside) }

func (p *Presumption) validate(m *Metadata) error {
	if m.Kind != "inferred" || m.SelfLesson() || !slices.Contains(PresumptionTypes, m.Type) || len(p.Sessions) > 8 {
		return fmt.Errorf("%w: only an inferred preference or lesson counts presumption sessions", ErrInvalid)
	}
	if len(m.SetAside) > 8 {
		return fmt.Errorf("%w: a presumption sets aside at most 8 sources", ErrInvalid)
	}
	for i, source := range m.SetAside {
		if err := source.Validate(); err != nil {
			return err
		}
		if slices.Contains(m.Sources, source) || slices.Contains(m.SetAside[:i], source) {
			return fmt.Errorf("%w: repeated memory source", ErrInvalid)
		}
	}
	for i, session := range p.Sessions {
		if !sessionName.MatchString(session) || slices.Contains(p.Sessions[:i], session) {
			return fmt.Errorf("%w: invalid presumption session", ErrInvalid)
		}
	}
	if p.ConfirmedIn != "" && (!slices.Contains(p.Sessions, p.ConfirmedIn) || len(p.Sessions) < PresumptionSessions || m.State == "held") {
		return fmt.Errorf("%w: a confirmed presumption names one of at least %d owner sessions", ErrInvalid, PresumptionSessions)
	}
	return nil
}

func (p *Presumption) clone() *Presumption {
	if p == nil {
		return nil
	}
	return &Presumption{Sessions: slices.Clone(p.Sessions), ConfirmedIn: p.ConfirmedIn}
}

type Sessions struct {
	Of    map[Source]string
	Times map[Source]time.Time
}

func CountPresumption(sources []Source, session func(Source) string, times map[Source]time.Time, prior *Presumption) *Presumption {
	first := map[string]time.Time{}
	for _, source := range sources {
		if source.Speaker != "owner" {
			continue
		}
		name := session(source)
		if name == "" {
			continue
		}
		if at, seen := first[name]; !seen || times[source].Before(at) {
			first[name] = times[source]
		}
	}
	sessions := make([]string, 0, len(first))
	for name := range first {
		sessions = append(sessions, name)
	}
	sort.Slice(sessions, func(i, j int) bool {
		if a, b := first[sessions[i]], first[sessions[j]]; !a.Equal(b) {
			return a.Before(b)
		}
		return sessions[i] < sessions[j]
	})
	presumption := &Presumption{Sessions: sessions}
	switch {
	case prior != nil && prior.ConfirmedIn != "" && slices.Contains(sessions, prior.ConfirmedIn):
		presumption.ConfirmedIn = prior.ConfirmedIn
	case len(sessions) >= PresumptionSessions:
		presumption.ConfirmedIn = sessions[len(sessions)-1]
	}
	return presumption
}

func OrderSources(sources []Source, times map[Source]time.Time) {
	slices.SortStableFunc(sources, func(a, b Source) int {
		if owner := ownerRank(a) - ownerRank(b); owner != 0 {
			return owner
		}
		return times[b].Compare(times[a])
	})
}

func ownerRank(source Source) int {
	if source.Speaker == "owner" {
		return 0
	}
	return 1
}

func OverlapsAny(marked []Source, source Source) bool {
	return slices.ContainsFunc(marked, func(f Source) bool {
		same := f.RunID == source.RunID && f.Sequence == source.Sequence && f.IntentID == source.IntentID &&
			f.Revision == source.Revision && f.GoalID == source.GoalID && f.Note == source.Note
		return same && (f.End == 0 || source.End == 0 || source.Start < f.End && f.Start < source.End)
	})
}

func (s *Store) Contradicted() ([]Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(); err != nil {
		return nil, err
	}
	histories := map[Key][]Record{}
	for _, record := range s.records {
		histories[record.Change.Key] = append(histories[record.Change.Key], record)
	}
	sources, seen := []Source{}, map[Source]bool{}
	for _, record := range s.records {
		history := histories[record.Change.Key]
		latest := history[len(history)-1]
		if record.Revision != latest.Revision || !latest.Change.Retract || latest.Change.Metadata == nil {
			continue
		}
		if !contradictsPrevious(history) {
			continue
		}
		for _, revision := range history {
			if meta := revision.Change.Metadata; meta != nil && (meta.Presumption != nil || meta.SelfLesson()) {
				for _, source := range meta.Sources {
					if !seen[source] {
						seen[source] = true
						sources = append(sources, source)
					}
				}
			}
		}
	}
	return sources, nil
}

func contradictsPrevious(history []Record) bool {
	latest := history[len(history)-1]
	if !latest.Change.Retract || latest.Change.Metadata == nil {
		return false
	}
	var prior *Metadata
	for i := len(history) - 2; i >= 0 && prior == nil; i-- {
		if !history[i].Change.Retract {
			prior = history[i].Change.Metadata
		}
	}
	return prior != nil && (prior.Presumption != nil || prior.SelfLesson()) && slices.ContainsFunc(latest.Change.Metadata.Sources, func(source Source) bool {
		return (source.Speaker == "owner" || prior.SelfLesson() && source.Evidence != "") && !slices.Contains(prior.Sources, source)
	})
}
