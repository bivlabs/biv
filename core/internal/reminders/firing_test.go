package reminders_test

import (
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/reminders"
)

func TestRemindersFiredKeepsWhatTheFiringDid(t *testing.T) {
	dir, seoul := t.TempDir(), remindZone(t, "Asia/Seoul")
	first := time.Date(2026, 3, 2, 9, 0, 0, 0, seoul)
	s := remindOpen(t, dir)
	daily := remindAdd(t, s, remindDraft(first, remindDaily), first.Add(-time.Hour))
	draft := remindDraft(first, remindOnce)
	draft.Words = "call back"
	once := remindAdd(t, s, draft, first.Add(-time.Hour))

	now := time.Date(2026, 3, 4, 10, 0, 0, 0, seoul)
	for _, bad := range [][2]string{{"", ""}, {"run-1", "refused"}, {"", "Not A Kind"}} {
		if _, err := s.Fired(remindWorkspace, daily.ID, now, bad[0], bad[1]); !errors.Is(err, reminders.ErrInvalid) {
			t.Fatalf("firing %q accepted: %v", bad, err)
		}
	}
	fired := remindFire(t, s, daily.ID, now)
	want := reminders.Firing{At: now.UTC(), Due: first.UTC(), Missed: 3, Run: "run-" + daily.ID}
	if fired.Last == nil || *fired.Last != want {
		t.Fatalf("last firing = %+v, want %+v", fired.Last, want)
	}
	refused, err := s.Fired(remindWorkspace, once.ID, now, "", "client_gone")
	if err != nil || refused.State != reminders.Done || refused.Last.Run != "" || refused.Last.Reason != "client_gone" || refused.Last.Missed != 1 {
		t.Fatalf("refused firing = %+v %v", refused, err)
	}
	if _, err := s.Pause(remindWorkspace, daily.ID, now); err != nil {
		t.Fatal(err)
	}
	s = remindReopen(t, s, dir)
	list, err := s.List(remindWorkspace)
	if err != nil || len(list) != 1 || list[0].Last == nil || *list[0].Last != want || list[0].State != reminders.Paused {
		t.Fatalf("last firing did not survive a pause and a reopen: %+v %v", list, err)
	}
}

func TestRemindersChangedAndNextAfter(t *testing.T) {
	seoul := remindZone(t, "Asia/Seoul")
	now := time.Date(2026, 3, 1, 20, 0, 0, 0, seoul)
	s := remindOpen(t, t.TempDir())
	if _, ok, err := s.NextAfter(now); ok || err != nil {
		t.Fatalf("an empty store has a next due time: %v", err)
	}
	changed := s.Changed()
	soon := remindAdd(t, s, remindDraft(now.Add(time.Hour), remindOnce), now)
	select {
	case <-changed:
	default:
		t.Fatal("adding a reminder did not signal a change")
	}
	later := remindDraft(now.Add(2*time.Hour), remindOnce)
	later.Words = "later"
	remindAdd(t, s, later, now)
	if next, ok, err := s.NextAfter(now); !ok || err != nil || !next.Equal(soon.Next) {
		t.Fatalf("next after now = %v %t %v", next, ok, err)
	}
	if next, ok, _ := s.NextAfter(soon.Next); !ok || !next.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("a reminder already due counted as later: %v", next)
	}
	changed = s.Changed()
	if _, err := s.Pause(remindWorkspace, soon.ID, now); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	default:
		t.Fatal("pausing a reminder did not signal a change")
	}
	if next, _, _ := s.NextAfter(now); !next.Equal(now.Add(2 * time.Hour)) {
		t.Fatalf("a paused reminder still sets the next due time: %v", next)
	}
}
