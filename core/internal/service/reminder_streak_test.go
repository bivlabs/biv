package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func (f *remindLife) streakDay(t *testing.T, r *ReminderRunner, start time.Time, day int) {
	t.Helper()
	f.set(start.AddDate(0, 0, day))
	f.sweep(t, r)
	f.reminderRuns(t)
}

func TestReminderStreakCountsFailedRunsThenRecovers(t *testing.T) {
	f := newRemindLife(t)
	start := f.now()
	daily := f.add(t, start, start.Add(-time.Minute), reminders.Daily)
	r := f.runner(t)
	failure := error(provider.ErrInvalidInput)
	f.backend.fail.Store(&failure)
	for day := range 3 {
		f.streakDay(t, r, start, day)
	}
	if e := f.entry(t, daily.ID); e.Failing == nil || e.Failing.Count != 2 || e.Last.Ended {
		t.Fatalf("before the third run is seen: failing %+v, last %+v", e.Failing, e.Last)
	}
	f.sweep(t, r)
	e := f.entry(t, daily.ID)
	if e.Failing == nil || *e.Failing != (reminders.Streak{Reason: "bad_request", Count: 3, Failures: 3}) || e.Last.Repeats != 3 || e.Last.Failed != "bad_request" {
		t.Fatalf("after three failed runs: failing %+v, last %+v", e.Failing, e.Last)
	}
	if got := f.notes(t, nil).Fired; len(got) != 1 || got[0].Turn != p.TurnID(e.Last.Run) || got[0].Outcome != p.ReminderRan ||
		!got[0].RunFailed || got[0].Reason != p.ReminderError || got[0].Repeats != 3 || got[0].RecoveredAfter != 0 {
		t.Fatalf("note after three failed runs %+v", got)
	}
	f.backend.fail.Store(nil)
	f.streakDay(t, r, start, 3)
	f.sweep(t, r)
	if e := f.entry(t, daily.ID); e.Failing != nil || e.Last.RecoveredAfter != 3 {
		t.Fatalf("after the success: failing %+v, last %+v", e.Failing, e.Last)
	}
	runs := f.reminderRuns(t)
	if len(runs) != 4 || runs[0].State != core.Failed || runs[3].State != core.Completed {
		t.Fatalf("reminder runs %+v", runs)
	}
	got := f.notes(t, nil)
	if len(got.Fired) != 1 || got.Fired[0].Reminder != daily.ID || got.Fired[0].RecoveredAfter != 3 ||
		got.Fired[0].Turn != p.TurnID(runs[3].ID) || got.Fired[0].Repeats != 0 || got.Fired[0].RunFailed || got.Fired[0].Reason != "" {
		t.Fatalf("note %+v", got.Fired)
	}
	data, err := json.Marshal(got)
	storagecheck.OK(t, err)
	if !strings.Contains(string(data), `"recovered_after":3`) {
		t.Fatalf("the JSON a script reads lacks the recovery: %s", data)
	}
}

func TestReminderStreakCountsRepeatedRefusalsInTheNote(t *testing.T) {
	f := newRemindLife(t)
	start := f.now()
	daily := f.add(t, start, start.Add(-time.Minute), reminders.Daily)
	reg, err := f.authority.Register(f.operator, control.Registration{RequestID: "reader", ClientName: "reader",
		Workspaces: []string{"/"}, Grants: []string{"read"}, ExpiresAt: time.Now().Add(time.Hour)})
	storagecheck.OK(t, err)
	reader, err := f.authority.Authenticate(reg.Token)
	storagecheck.OK(t, err)
	storagecheck.OK(t, f.authority.Revoke(f.operator, f.who.Descriptor().ID))
	r := f.runner(t)
	for day := range 3 {
		f.streakDay(t, r, start, day)
	}
	if e := f.entry(t, daily.ID); e.Failing == nil || *e.Failing != (reminders.Streak{Reason: ReminderClientGone, Count: 3, Failures: 3}) {
		t.Fatalf("failing %+v", e.Failing)
	}
	f.s.Reminders = f.store
	note, err := ThreadReminders{Threads: f.s, Now: f.now}.Read(f.ctx, reader, p.ThreadRemindersParams{Thread: f.thread})
	storagecheck.OK(t, err)
	got := note.Fired
	if len(got) != 1 || got[0].Outcome != p.ReminderNotRun || got[0].Reason != p.ReminderNotAllowed || got[0].Repeats != 3 || got[0].RecoveredAfter != 0 {
		t.Fatalf("note %+v", got)
	}
}

func TestReminderStreakFailureKeyIsAFixedWord(t *testing.T) {
	for reason, want := range map[string]string{"bad_request": "bad_request", "auth_revoked": "auth_revoked",
		"": ReminderRunFailed, "some text from a provider": ReminderRunFailed} {
		run := core.Run{State: core.Failed, Failure: &core.RunFailure{FailureReason: reason}}
		if got := reminderFailureKey(run); got != want {
			t.Errorf("key for %q = %q, want %q", reason, got, want)
		}
	}
	if got := reminderFailureKey(core.Run{State: core.Failed}); got != ReminderRunFailed {
		t.Errorf("key without a failure = %q", got)
	}
}

func TestReminderStreakFoldsTheRowsACountStandsFor(t *testing.T) {
	due := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	row := func(reminder string, day int, outcome p.ReminderOutcome, turn p.TurnID) p.ReminderFired {
		return p.ReminderFired{Reminder: reminder, Due: due.AddDate(0, 0, day), Missed: 1, Outcome: outcome, Turn: turn}
	}
	fired := []p.ReminderFired{row("a", 0, p.ReminderRan, "ok-0"), row("a", 1, p.ReminderRan, "bad-1"), row("b", 1, p.ReminderRan, "other"),
		row("a", 2, p.ReminderRan, "bad-2"), row("a", 3, p.ReminderRan, "ok-3")}
	fired[1].RunFailed, fired[3].RunFailed, fired[4].RecoveredAfter = true, true, 2
	got := reminderNoteFold(fired)
	if len(got) != 3 || got[0].Turn != "ok-0" || got[1].Turn != "other" || got[2].Turn != "ok-3" {
		t.Fatalf("folded %+v", got)
	}
}
