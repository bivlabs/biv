package reminders

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

type Streak struct {
	Reason   string `json:"reason"`
	Count    int    `json:"count"`
	Failures int    `json:"failures"`
}

func (s *Streak) validate() error {
	if s == nil {
		return nil
	}
	if s.Reason == "" || len(s.Reason) > maxReason || !machineWord(s.Reason) || s.Count < 1 || s.Failures < s.Count {
		return fmt.Errorf("%w: malformed failure streak", ErrInvalid)
	}
	return nil
}

func sameStreak(a, b *Streak) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func streakAfter(prev *Streak, reason string) *Streak {
	if prev == nil {
		return &Streak{Reason: reason, Count: 1, Failures: 1}
	}
	next := Streak{Reason: reason, Count: 1, Failures: prev.Failures + 1}
	if prev.Reason == reason {
		next.Count = prev.Count + 1
	}
	return &next
}

type RunEnd int

const (
	RunStopped RunEnd = iota
	RunSucceeded
	RunFailed
)

func (s *Store) Settled(workspace, id, run string, end RunEnd, failed string, now time.Time) (Entry, error) {
	if (end == RunFailed) == (failed == "") || end < RunStopped || end > RunFailed {
		return Entry{}, fmt.Errorf("%w: a failed run, and only one, names its failure", ErrInvalid)
	}
	return s.update(workspace, id, now, settled, func(e *Entry, _ schedule, _ time.Time) (bool, error) {
		if e.Last == nil || e.Last.Run == "" || e.Last.Run != run || e.Last.Ended {
			return false, fmt.Errorf("%w: only the last firing's open run settles", ErrState)
		}
		last := *e.Last
		last.Ended = true
		switch end {
		case RunFailed:
			e.Failing = streakAfter(e.Failing, failed)
			last.Failed, last.Repeats = failed, e.Failing.Count
		case RunSucceeded:
			if e.Failing != nil {
				last.RecoveredAfter, e.Failing = e.Failing.Failures, nil
			}
		}
		if err := last.validate(); err != nil {
			return false, err
		}
		e.Last = &last
		return true, nil
	})
}

func (s *Store) Unsettled() ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil, ErrClosed
	}
	open := []Entry{}
	for _, e := range s.entries {
		if e.Last != nil && e.Last.Run != "" && !e.Last.Ended {
			open = append(open, e)
		}
	}
	slices.SortFunc(open, func(a, b Entry) int { return cmp.Or(a.Last.At.Compare(b.Last.At), cmp.Compare(a.ID, b.ID)) })
	return open, nil
}

func firedStreakValid(prev, next Entry) bool {
	last := next.Last
	if last == nil {
		return sameStreak(prev.Failing, next.Failing)
	}
	if last.Ended || last.Failed != "" || last.RecoveredAfter != 0 {
		return false
	}
	if last.Reason == "" {
		return last.Repeats == 0 && sameStreak(prev.Failing, next.Failing)
	}
	want := streakAfter(prev.Failing, last.Reason)
	return sameStreak(want, next.Failing) && last.Repeats == want.Count
}

func settledCheck(prev, next Entry) error {
	p, n := prev.Last, next.Last
	ok := p != nil && n != nil && p.Run != "" && !p.Ended && n.Ended && n.Run == p.Run && n.At.Equal(p.At) &&
		n.Due.Equal(p.Due) && n.Missed == p.Missed && n.Reason == "" && next.State == prev.State &&
		next.Next.Equal(prev.Next) && next.LastFired.Equal(prev.LastFired)
	if ok {
		switch {
		case n.Failed != "":
			want := streakAfter(prev.Failing, n.Failed)
			ok = sameStreak(want, next.Failing) && n.Repeats == want.Count && n.RecoveredAfter == 0
		case prev.Failing != nil && next.Failing == nil:
			ok = n.Repeats == 0 && n.RecoveredAfter == prev.Failing.Failures
		default:
			ok = n.Repeats == 0 && n.RecoveredAfter == 0 && sameStreak(prev.Failing, next.Failing)
		}
	}
	if !ok {
		return fmt.Errorf("%w: only the last firing's open run settles", ErrState)
	}
	return nil
}
