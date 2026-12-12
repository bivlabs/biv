package reminders_test

import (
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/reminders"
)

func streakFired(t *testing.T, s *reminders.Store, id string, now time.Time, run, reason string) reminders.Entry {
	t.Helper()
	e, err := s.Fired(remindWorkspace, id, now, run, reason)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func streakSettled(t *testing.T, s *reminders.Store, id, run string, end reminders.RunEnd, failed string, now time.Time) reminders.Entry {
	t.Helper()
	e, err := s.Settled(remindWorkspace, id, run, end, failed, now)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func streakIs(t *testing.T, e reminders.Entry, want *reminders.Streak, repeats int) {
	t.Helper()
	if (e.Failing == nil) != (want == nil) || want != nil && *e.Failing != *want || e.Last == nil || e.Last.Repeats != repeats {
		t.Fatalf("streak %+v, repeats %+v; want %+v, %d", e.Failing, e.Last, want, repeats)
	}
}

func TestRemindersStreakCountsTheSameFailureAndResetsOnAnother(t *testing.T) {
	dir, seoul := t.TempDir(), remindZone(t, "Asia/Seoul")
	first := time.Date(2026, 3, 2, 9, 0, 0, 0, seoul)
	s := remindOpen(t, dir)
	e := remindAdd(t, s, remindDraft(first, remindDaily), first.Add(-time.Hour))
	for day := range 3 {
		e = streakFired(t, s, e.ID, first.AddDate(0, 0, day), "", "sign_in_required")
	}
	streakIs(t, e, &reminders.Streak{Reason: "sign_in_required", Count: 3, Failures: 3}, 3)
	e = streakFired(t, s, e.ID, first.AddDate(0, 0, 3), "", "refused")
	streakIs(t, e, &reminders.Streak{Reason: "refused", Count: 1, Failures: 4}, 1)
	s = remindReopen(t, s, dir)
	list, err := s.List(remindWorkspace)
	if err != nil || len(list) != 1 {
		t.Fatalf("after reopen: %+v %v", list, err)
	}
	streakIs(t, list[0], &reminders.Streak{Reason: "refused", Count: 1, Failures: 4}, 1)
}

func TestRemindersStreakRecoversAfterFailedRuns(t *testing.T) {
	dir, seoul := t.TempDir(), remindZone(t, "Asia/Seoul")
	first := time.Date(2026, 3, 2, 9, 0, 0, 0, seoul)
	s := remindOpen(t, dir)
	e := remindAdd(t, s, remindDraft(first, remindDaily), first.Add(-time.Hour))
	if _, err := s.Settled(remindWorkspace, e.ID, "run-0", reminders.RunFailed, "", first); !errors.Is(err, reminders.ErrInvalid) {
		t.Fatalf("a failed end without its word was accepted: %v", err)
	}
	for day, end := range []reminders.RunEnd{reminders.RunFailed, reminders.RunFailed, reminders.RunStopped, reminders.RunFailed} {
		at := first.AddDate(0, 0, day)
		run := "run-" + at.Format("0102")
		if open := streakFired(t, s, e.ID, at, run, ""); open.Last.Ended || open.Last.Repeats != 0 {
			t.Fatalf("a started run counted before it ended: %+v", open.Last)
		}
		failed := ""
		if end == reminders.RunFailed {
			failed = "bad_request"
		}
		e = streakSettled(t, s, e.ID, run, end, failed, at.Add(time.Minute))
	}
	streakIs(t, e, &reminders.Streak{Reason: "bad_request", Count: 3, Failures: 3}, 3)
	at := first.AddDate(0, 0, 4)
	streakFired(t, s, e.ID, at, "run-ok", "")
	e = streakSettled(t, s, e.ID, "run-ok", reminders.RunSucceeded, "", at.Add(time.Minute))
	if e.Failing != nil || e.Last.RecoveredAfter != 3 || !e.Last.Ended || e.Last.Failed != "" {
		t.Fatalf("after the success: failing %+v, last %+v", e.Failing, e.Last)
	}
	s = remindReopen(t, s, dir)
	if list, err := s.List(remindWorkspace); err != nil || len(list) != 1 || list[0].Failing != nil || list[0].Last.RecoveredAfter != 3 {
		t.Fatalf("after reopen: %+v %v", list, err)
	}
}

func TestRemindersStreakLeavesOutARunAFiringReplaced(t *testing.T) {
	seoul := remindZone(t, "Asia/Seoul")
	first := time.Date(2026, 3, 2, 9, 0, 0, 0, seoul)
	s := remindOpen(t, t.TempDir())
	e := remindAdd(t, s, remindDraft(first, remindDaily), first.Add(-time.Hour))
	streakFired(t, s, e.ID, first, "run-1", "")
	streakSettled(t, s, e.ID, "run-1", reminders.RunFailed, "bad_request", first.Add(time.Minute))
	streakFired(t, s, e.ID, first.AddDate(0, 0, 1), "run-2", "")
	streakFired(t, s, e.ID, first.AddDate(0, 0, 2), "run-3", "")
	if _, err := s.Settled(remindWorkspace, e.ID, "run-2", reminders.RunFailed, "bad_request", first.AddDate(0, 0, 2)); !errors.Is(err, reminders.ErrState) {
		t.Fatalf("a replaced run settled: %v", err)
	}
	open, err := s.Unsettled()
	if err != nil || len(open) != 1 || open[0].Last.Run != "run-3" || open[0].Failing == nil || open[0].Failing.Count != 1 {
		t.Fatalf("open runs %+v %v", open, err)
	}
	e = streakSettled(t, s, e.ID, "run-3", reminders.RunFailed, "bad_request", first.AddDate(0, 0, 2).Add(time.Minute))
	streakIs(t, e, &reminders.Streak{Reason: "bad_request", Count: 2, Failures: 2}, 2)
	if _, err := s.Settled(remindWorkspace, e.ID, "run-3", reminders.RunSucceeded, "", first.AddDate(0, 0, 3)); !errors.Is(err, reminders.ErrState) {
		t.Fatalf("a run settled twice: %v", err)
	}
}
