package reminders

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"
	"unicode/utf8"

	_ "time/tzdata"
)

var (
	ErrInvalid  = errors.New("invalid reminder")
	ErrNotFound = errors.New("no such reminder in this workspace")
	ErrLimit    = errors.New("too many reminders")
	ErrState    = errors.New("the reminder's state does not allow this change")
	ErrNotDue   = errors.New("the reminder is not due yet")
	ErrClosed   = errors.New("the reminder store is closed")
)

const (
	MaxLive         = 50
	MinEveryMinutes = 15
	MaxEveryMinutes = 7 * 24 * 60

	maxWords        = 2000
	maxConversation = 256
	maxID           = 64
	maxRun          = 128
	maxReason       = 64
)

type Repeat string

const (
	Once         Repeat = "once"
	Daily        Repeat = "daily"
	Weekly       Repeat = "weekly"
	EveryMinutes Repeat = "every_minutes"
)

type Recurrence struct {
	Repeat  Repeat `json:"repeat"`
	Minutes int    `json:"minutes,omitempty"`
}

type State string

const (
	Active    State = "active"
	Paused    State = "paused"
	Cancelled State = "cancelled"
	Done      State = "done"
)

func (s State) live() bool { return s == Active || s == Paused }

type Draft struct {
	ID           string
	Workspace    string
	Conversation string
	Words        string
	First        time.Time
	Zone         string
	Recurrence   Recurrence
}

type Firing struct {
	At             time.Time `json:"at"`
	Due            time.Time `json:"due"`
	Missed         int       `json:"missed"`
	Run            string    `json:"run,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	Ended          bool      `json:"ended,omitempty"`
	Failed         string    `json:"failed,omitempty"`
	Repeats        int       `json:"repeats,omitempty"`
	RecoveredAfter int       `json:"recovered_after,omitempty"`
}

func (f *Firing) validate() error {
	if f == nil {
		return nil
	}
	if !utc(f.At) || !utc(f.Due) || f.Due.After(f.At) || f.Missed < 1 || (f.Run == "") == (f.Reason == "") ||
		len(f.Run) > maxRun || !utf8.ValidString(f.Run) || len(f.Reason) > maxReason || !machineWord(f.Reason) ||
		!f.endValid() {
		return fmt.Errorf("%w: malformed firing", ErrInvalid)
	}
	return nil
}

func (f *Firing) endValid() bool {
	failed := f.Reason != "" || f.Failed != ""
	return (f.Run != "" || !f.Ended) && (f.Ended || f.Failed == "" && f.RecoveredAfter == 0) &&
		len(f.Failed) <= maxReason && machineWord(f.Failed) && f.Repeats >= 0 && f.RecoveredAfter >= 0 &&
		(failed || f.Repeats == 0) && (!failed || f.RecoveredAfter == 0)
}

func machineWord(s string) bool {
	for _, r := range s {
		if (r < 'a' || r > 'z') && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

func sameFiring(a, b *Firing) bool {
	return a == nil && b == nil || a != nil && b != nil && a.At.Equal(b.At) && a.Due.Equal(b.Due) &&
		a.Missed == b.Missed && a.Run == b.Run && a.Reason == b.Reason && a.Ended == b.Ended && a.Failed == b.Failed &&
		a.Repeats == b.Repeats && a.RecoveredAfter == b.RecoveredAfter
}

type Entry struct {
	ID           string     `json:"id"`
	Workspace    string     `json:"workspace"`
	Conversation string     `json:"conversation"`
	Words        string     `json:"words"`
	First        time.Time  `json:"first"`
	Zone         string     `json:"zone"`
	Recurrence   Recurrence `json:"recurrence"`
	State        State      `json:"state"`
	Created      time.Time  `json:"created"`
	LastFired    time.Time  `json:"last_fired,omitzero"`
	Next         time.Time  `json:"next"`
	Last         *Firing    `json:"last,omitempty"`
	Failing      *Streak    `json:"failing,omitempty"`
}

type Due struct {
	Entry  Entry `json:"entry"`
	Missed int   `json:"missed"`
}

func (r Recurrence) validate() error {
	switch r.Repeat {
	case Once, Daily, Weekly:
		if r.Minutes != 0 {
			return fmt.Errorf("%w: only an every-minutes repeat has an interval", ErrInvalid)
		}
	case EveryMinutes:
		if r.Minutes < MinEveryMinutes || r.Minutes > MaxEveryMinutes {
			return fmt.Errorf("%w: a repeat runs every %d to %d minutes", ErrInvalid, MinEveryMinutes, MaxEveryMinutes)
		}
	default:
		return fmt.Errorf("%w: unknown repeat %q", ErrInvalid, r.Repeat)
	}
	return nil
}

func (d Draft) validate() error {
	switch {
	case !filepath.IsAbs(d.Workspace) || filepath.Clean(d.Workspace) != d.Workspace:
		return fmt.Errorf("%w: a reminder needs an absolute, clean workspace path", ErrInvalid)
	case d.Conversation == "" || len(d.Conversation) > maxConversation:
		return fmt.Errorf("%w: a reminder needs its conversation", ErrInvalid)
	case d.Words == "" || len(d.Words) > maxWords || !utf8.ValidString(d.Words):
		return fmt.Errorf("%w: a reminder needs the person's words, at most %d bytes", ErrInvalid, maxWords)
	case d.First.IsZero():
		return fmt.Errorf("%w: a reminder needs its first due time", ErrInvalid)
	case len(d.ID) > maxID || !utf8.ValidString(d.ID):
		return fmt.Errorf("%w: a reminder ID is at most %d bytes", ErrInvalid, maxID)
	}
	if _, err := time.LoadLocation(d.Zone); err != nil || d.Zone == "" {
		return fmt.Errorf("%w: unknown time zone %q", ErrInvalid, d.Zone)
	}
	return d.Recurrence.validate()
}

func utc(t time.Time) bool {
	_, offset := t.Zone()
	return !t.IsZero() && offset == 0
}

func (e Entry) validate() error {
	d := Draft{Workspace: e.Workspace, Conversation: e.Conversation, Words: e.Words,
		First: e.First, Zone: e.Zone, Recurrence: e.Recurrence}
	if err := d.validate(); err != nil {
		return err
	}
	if e.ID == "" || !utc(e.First) || !utc(e.Created) || !utc(e.Next) || e.Next.Before(e.First) ||
		!e.LastFired.IsZero() && !utc(e.LastFired) || e.Last != nil && !e.Last.At.Equal(e.LastFired) {
		return fmt.Errorf("%w: malformed identity or instants", ErrInvalid)
	}
	if err := e.Last.validate(); err != nil {
		return err
	}
	if err := e.Failing.validate(); err != nil {
		return err
	}
	switch e.State {
	case Active, Paused, Cancelled, Done:
	default:
		return fmt.Errorf("%w: unknown state %q", ErrInvalid, e.State)
	}
	return nil
}
