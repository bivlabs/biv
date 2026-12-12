package reminders

import (
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

type change string

const (
	added     change = "added"
	paused    change = "paused"
	resumed   change = "resumed"
	cancelled change = "cancelled"
	fired     change = "fired"
	settled   change = "settled"
	snapshot  change = "snapshot"
)

type record struct {
	Version  int       `json:"v"`
	Sequence uint64    `json:"seq"`
	Change   change    `json:"change"`
	At       time.Time `json:"at"`
	Entry    Entry     `json:"entry"`
}

type Store struct {
	mu      sync.Mutex
	file    *os.File
	log     *recordlog.Log
	entries map[string]Entry
	touched map[string]time.Time
	changed chan struct{}
}

func Open(stateDir string) (*Store, error) {
	file, err := openFile(filepath.Join(stateDir, "reminders"))
	if err != nil {
		return nil, fmt.Errorf("open reminders: %w", err)
	}
	s := &Store{file: file, entries: map[string]Entry{}, touched: map[string]time.Time{}, changed: make(chan struct{})}
	s.log, err = recordlog.Open(file, func(sequence uint64, raw []byte) error {
		var r record
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		if r.Sequence != sequence {
			return fmt.Errorf("%w: record sequence %d at line %d", ErrInvalid, r.Sequence, sequence)
		}
		if err := s.check(r); err != nil {
			return err
		}
		s.entries[r.Entry.ID], s.touched[r.Entry.ID] = r.Entry, r.At
		return nil
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("replay reminders: %w", err), file.Close())
	}
	if s.log.Count() > compactAfter {
		if err := s.compactLocked(); err != nil {
			return nil, errors.Join(fmt.Errorf("compact reminders: %w", err), s.Close())
		}
	}
	return s, nil
}

func openFile(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(dir); err != nil {
		return nil, err
	} else if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("the reminder directory must be a private directory")
	}
	path := filepath.Join(dir, "reminders.jsonl")
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err == nil {
		var named os.FileInfo
		named, err = os.Lstat(path)
		if err == nil && (!named.Mode().IsRegular() || !os.SameFile(named, opened) || named.Mode().Perm()&0o077 != 0) {
			err = errors.New("the reminder log must be a private regular file")
		}
	}
	if err == nil {
		err = errors.Join(syncDir(dir), syncDir(filepath.Dir(dir)))
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

func (s *Store) check(r record) error {
	next := r.Entry
	if r.Version != 1 || !utc(r.At) {
		return fmt.Errorf("%w: record version or time", ErrInvalid)
	}
	if err := next.validate(); err != nil {
		return err
	}
	prev, known := s.entries[next.ID]
	if r.Change == snapshot {
		if known {
			return fmt.Errorf("%w: a snapshot opens its reminder's history", ErrInvalid)
		}
		return nil
	}
	if r.Change == added {
		if next.Last != nil || next.Failing != nil {
			return fmt.Errorf("%w: a new reminder has not fired", ErrInvalid)
		}
		if known || next.State != Active || !next.LastFired.IsZero() || !next.Next.Equal(next.First) || !next.Created.Equal(r.At) {
			return fmt.Errorf("%w: a reminder is added once, active and not yet fired", ErrInvalid)
		}
		return nil
	}
	if !known || !sameRequest(prev, next) || next.Next.Before(prev.Next) {
		return fmt.Errorf("%w: a change must keep its reminder's request", ErrInvalid)
	}
	switch r.Change {
	case fired:
		return firedCheck(prev, next, r.At)
	case settled:
		return settledCheck(prev, next)
	}
	var ok bool
	switch r.Change {
	case paused:
		ok = prev.State == Active && next.State == Paused
	case resumed:
		ok = prev.State == Paused && next.State == Active
	case cancelled:
		ok = prev.State.live() && next.State == Cancelled
	}
	if !ok || !next.LastFired.Equal(prev.LastFired) || !sameFiring(prev.Last, next.Last) || !sameStreak(prev.Failing, next.Failing) {
		return fmt.Errorf("%w: %s from %s to %s", ErrState, r.Change, prev.State, next.State)
	}
	return nil
}

func firedCheck(prev, next Entry, at time.Time) error {
	ended := next.State == Done && prev.Recurrence.Repeat == Once
	if prev.State != Active || !(next.State == Active || ended) || !next.LastFired.Equal(at) || at.Before(prev.Next) ||
		next.Last != nil && !next.Last.Due.Equal(prev.Next) || !firedStreakValid(prev, next) {
		return fmt.Errorf("%w: only a due, active reminder fires", ErrState)
	}
	return nil
}

func sameRequest(a, b Entry) bool {
	return a.ID == b.ID && a.Workspace == b.Workspace && a.Conversation == b.Conversation && a.Words == b.Words &&
		a.First.Equal(b.First) && a.Zone == b.Zone && a.Recurrence == b.Recurrence && a.Created.Equal(b.Created)
}

func (s *Store) commitLocked(c change, at time.Time, e Entry) (Entry, error) {
	r := record{Version: 1, Sequence: s.log.Count() + 1, Change: c, At: at, Entry: e}
	if err := s.check(r); err != nil {
		return Entry{}, err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return Entry{}, err
	}
	if err := s.log.Append(raw); err != nil {
		return Entry{}, fmt.Errorf("persist reminder: %w", err)
	}
	s.entries[e.ID], s.touched[e.ID] = e, at
	close(s.changed)
	s.changed = make(chan struct{})
	if s.log.Count() > compactAfter {
		if err := s.compactLocked(); err != nil {
			return e, fmt.Errorf("compact reminders: %w", err)
		}
	}
	return e, nil
}

func (s *Store) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

func (s *Store) NextAfter(now time.Time) (next time.Time, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return time.Time{}, false, ErrClosed
	}
	for _, e := range s.entries {
		if e.State == Active && e.Next.After(now) && (!ok || e.Next.Before(next)) {
			next, ok = e.Next, true
		}
	}
	return next, ok, nil
}

func (s *Store) Add(d Draft, now time.Time) (Entry, error) {
	if err := d.validate(); err != nil {
		return Entry{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return Entry{}, ErrClosed
	}
	id := cmp.Or(d.ID, rand.Text())
	if e, known := s.entries[id]; known {
		if !sameRequest(e, Entry{ID: id, Workspace: d.Workspace, Conversation: d.Conversation, Words: d.Words,
			First: d.First.UTC(), Zone: d.Zone, Recurrence: d.Recurrence, Created: e.Created}) {
			return Entry{}, fmt.Errorf("%w: the reminder ID is taken by another request", ErrInvalid)
		}
		return e, nil
	}
	if d.First.Before(now) {
		return Entry{}, fmt.Errorf("%w: the first due time has already passed", ErrInvalid)
	}
	live := 0
	for _, e := range s.entries {
		if e.Workspace == d.Workspace && e.State.live() {
			live++
		}
	}
	if live >= MaxLive {
		return Entry{}, fmt.Errorf("%w: a workspace keeps at most %d reminders; cancel one before adding another", ErrLimit, MaxLive)
	}
	now = now.UTC()
	first := d.First.UTC()
	return s.commitLocked(added, now, Entry{ID: id, Workspace: d.Workspace, Conversation: d.Conversation,
		Words: d.Words, First: first, Zone: d.Zone, Recurrence: d.Recurrence, State: Active, Created: now, Next: first})
}

func (s *Store) List(workspace string) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil, ErrClosed
	}
	list := []Entry{}
	for _, e := range s.entries {
		if e.Workspace == workspace && e.State.live() {
			list = append(list, e)
		}
	}
	slices.SortFunc(list, func(a, b Entry) int { return cmp.Or(a.Next.Compare(b.Next), cmp.Compare(a.ID, b.ID)) })
	return list, nil
}

func (s *Store) Conversation(workspace, conversation string) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil, ErrClosed
	}
	list := []Entry{}
	for _, e := range s.entries {
		if e.Workspace == workspace && e.Conversation == conversation {
			list = append(list, e)
		}
	}
	slices.SortFunc(list, func(a, b Entry) int { return cmp.Or(a.Created.Compare(b.Created), cmp.Compare(a.ID, b.ID)) })
	return list, nil
}

func (s *Store) Due(now time.Time) ([]Due, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil, ErrClosed
	}
	due := []Due{}
	for _, e := range s.entries {
		if e.State != Active || e.Next.After(now) {
			continue
		}
		plan, err := scheduleOf(e)
		if err != nil {
			return nil, err
		}
		due = append(due, Due{Entry: e, Missed: plan.last(now) - plan.last(e.Next) + 1})
	}
	slices.SortFunc(due, func(a, b Due) int {
		return cmp.Or(a.Entry.Next.Compare(b.Entry.Next), cmp.Compare(a.Entry.ID, b.Entry.ID))
	})
	return due, nil
}

func (s *Store) Fired(workspace, id string, now time.Time, run, reason string) (Entry, error) {
	return s.update(workspace, id, now, fired, func(e *Entry, plan schedule, now time.Time) (bool, error) {
		switch {
		case e.State != Active:
			return false, fmt.Errorf("%w: a %s reminder does not fire", ErrState, e.State)
		case e.Next.After(now):
			return false, ErrNotDue
		}
		e.Last = &Firing{At: now, Due: e.Next, Missed: plan.last(now) - plan.last(e.Next) + 1, Run: run, Reason: reason}
		if reason != "" {
			e.Failing = streakAfter(e.Failing, reason)
			e.Last.Repeats = e.Failing.Count
		}
		if err := e.Last.validate(); err != nil {
			return false, err
		}
		e.LastFired = now
		if next, ok := plan.following(now); ok {
			e.Next = next
		} else {
			e.State = Done
		}
		return true, nil
	})
}

func (s *Store) Pause(workspace, id string, now time.Time) (Entry, error) {
	return s.update(workspace, id, now, paused, func(e *Entry, _ schedule, _ time.Time) (bool, error) {
		switch e.State {
		case Paused:
			return false, nil
		case Active:
			e.State = Paused
			return true, nil
		}
		return false, fmt.Errorf("%w: a %s reminder cannot be paused", ErrState, e.State)
	})
}

func (s *Store) Resume(workspace, id string, now time.Time) (Entry, error) {
	return s.update(workspace, id, now, resumed, func(e *Entry, plan schedule, now time.Time) (bool, error) {
		switch e.State {
		case Active:
			return false, nil
		case Paused:
			e.State = Active
			if e.Recurrence.Repeat != Once && e.Next.Before(now) {
				e.Next = plan.at(plan.last(now))
				if e.Next.Before(now) {
					e.Next, _ = plan.following(now)
				}
			}
			return true, nil
		}
		return false, fmt.Errorf("%w: a %s reminder cannot be resumed", ErrState, e.State)
	})
}

func (s *Store) Cancel(workspace, id string, now time.Time) (Entry, error) {
	return s.update(workspace, id, now, cancelled, func(e *Entry, _ schedule, _ time.Time) (bool, error) {
		switch {
		case e.State == Cancelled:
			return false, nil
		case e.State.live():
			e.State = Cancelled
			return true, nil
		}
		return false, fmt.Errorf("%w: a %s reminder cannot be cancelled", ErrState, e.State)
	})
}

func (s *Store) update(workspace, id string, now time.Time, c change,
	edit func(*Entry, schedule, time.Time) (bool, error)) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return Entry{}, ErrClosed
	}
	e, ok := s.entries[id]
	if !ok || e.Workspace != workspace {
		return Entry{}, ErrNotFound
	}
	plan, err := scheduleOf(e)
	if err != nil {
		return Entry{}, err
	}
	now = now.UTC()
	changed, err := edit(&e, plan, now)
	if err != nil || !changed {
		return e, err
	}
	return s.commitLocked(c, now, e)
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil
	}
	err := s.file.Close()
	s.file, s.log = nil, nil
	return err
}
