package service

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestReminderRunsOnceInItsConversation(t *testing.T) {
	f := newRemindLife(t)
	now := f.now()
	daily := f.add(t, now, now.Add(-time.Minute), reminders.Daily)
	r := f.runner(t)
	if wake := f.sweep(t, r); !wake.Equal(now.AddDate(0, 0, 1)) {
		t.Fatalf("next wake = %v, want the next day", wake)
	}
	runs := f.reminderRuns(t)
	if len(runs) != 1 {
		t.Fatalf("reminder runs = %d, want 1", len(runs))
	}
	run, q := runs[0], runs[0].Request
	if run.SessionID != core.SessionID(f.thread) || q.Workspace != f.ws || !q.Unattended || run.Attendance != p.Unattended ||
		q.ClientID != f.who.Descriptor().ID || q.Loop.Version != 1 || q.Prompt != daily.Words ||
		*q.Reminder != (core.ReminderOrigin{ID: daily.ID, Due: now, Missed: 1}) || run.State != core.Completed {
		t.Fatalf("reminder run = %+v", run)
	}
	if offered := f.backend.offered(run.ID); len(offered) == 0 || slices.ContainsFunc(offered, func(name string) bool {
		return name == "set_reminder" || name == "list_reminders" || name == "change_reminder"
	}) {
		t.Fatalf("a reminder run was offered %v", offered)
	}
	e := f.entry(t, daily.ID)
	if e.Last == nil || e.Last.Run != string(run.ID) || e.Last.Missed != 1 || !e.Last.Due.Equal(now) || !e.Next.Equal(now.AddDate(0, 0, 1)) {
		t.Fatalf("entry after firing = %+v %+v", e, e.Last)
	}
	f.sweep(t, r)
	if n := len(f.reminderRuns(t)); n != 1 {
		t.Fatalf("a second sweep started %d runs", n)
	}
}

func TestReminderWaitsOutAPlanLimitThenRunsOnce(t *testing.T) {
	for _, change := range []string{"none", "pause", "cancel"} {
		t.Run(change, func(t *testing.T) {
			f := newRemindLife(t)
			now := f.now()
			reset := now.Add(time.Minute)
			storagecheck.OK(t, f.e.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", BindingID: f.first.Request.AuthBindingID,
				Windows: []quota.Window{{Name: "primary", UsedPercent: 100, ResetAt: &reset}}, ObservedAt: now, Source: "response"}))
			daily := f.add(t, now, now.Add(-time.Minute), reminders.Daily)
			r := f.runner(t)
			if wake := f.sweep(t, r); !wake.Equal(reset.Add(time.Second)) {
				t.Fatalf("wake = %v, want the reset", wake)
			}
			if n := len(f.reminderRuns(t)); n != 0 || f.entry(t, daily.ID).Last != nil {
				t.Fatalf("a spent plan started %d runs or recorded a firing", n)
			}
			switch change {
			case "pause":
				_, err := f.store.Pause(f.ws, daily.ID, now)
				storagecheck.OK(t, err)
			case "cancel":
				_, err := f.store.Cancel(f.ws, daily.ID, now)
				storagecheck.OK(t, err)
			}
			f.set(reset.Add(time.Second))
			wake := f.sweep(t, r)
			runs := f.reminderRuns(t)
			if change != "none" {
				if len(runs) != 0 || !wake.IsZero() || len(r.waits) != 0 {
					t.Fatalf("after %s: runs %d, wake %v, waits %v", change, len(runs), wake, r.waits)
				}
				return
			}
			if len(runs) != 1 || runs[0].Request.Reminder.Missed != 1 || f.entry(t, daily.ID).Last.Run != string(runs[0].ID) {
				t.Fatalf("after the reset: %+v", runs)
			}
		})
	}
}

func TestReminderMissedCopiesRunOnce(t *testing.T) {
	f := newRemindLife(t)
	now := f.now()
	first := now.Add(-49 * time.Hour)
	daily := f.add(t, first, first.Add(-time.Minute), reminders.Daily)
	f.sweep(t, f.runner(t))
	runs := f.reminderRuns(t)
	if len(runs) != 1 || *runs[0].Request.Reminder != (core.ReminderOrigin{ID: daily.ID, Due: first, Missed: 3}) {
		t.Fatalf("missed copies started %+v", runs)
	}
	if e := f.entry(t, daily.ID); e.Last.Missed != 3 || !e.Next.Equal(first.AddDate(0, 0, 3)) {
		t.Fatalf("entry after the catch-up = %+v %+v", e, e.Last)
	}
}

func TestReminderHoldsWhatNeedsThePersonsYes(t *testing.T) {
	f := newRemindLife(t)
	t.Setenv("HOME", f.ws)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(f.ws, ".config"))
	target := filepath.Join(f.ws, ".zshrc")
	storagecheck.OK(t, os.WriteFile(target, []byte("old"), 0o600))
	f.backend.write.Store(true)
	now := f.now()
	f.add(t, now, now.Add(-time.Minute), reminders.Once)
	f.sweep(t, f.runner(t))
	var id core.RunID
	var held core.ApprovalView
	for _, run := range f.e.List() {
		if run.Request.Reminder != nil {
			id = run.ID
		}
	}
	for {
		run, changed, err := f.e.Status(id)
		storagecheck.OK(t, err)
		list, err := f.e.Approvals(id)
		storagecheck.OK(t, err)
		if len(list) != 0 {
			if len(list) != 1 || list[0].State != "pending" || !core.IsProtectedApproval(list[0].ID) || run.State != core.Running {
				t.Fatalf("the protected write was not held for the person: %+v, run %s", list, run.State)
			}
			held = list[0]
			break
		}
		if run.State != core.Running {
			t.Fatalf("the run ended %s without holding the write", run.State)
		}
		select {
		case <-changed:
		case <-f.ctx.Done():
			t.Fatal("the run neither held nor ended")
		}
	}
	q := held.Requested
	if _, err := f.s.DecideProtected(WithAttendanceConnection(f.ctx, f.who), f.who, p.ApprovalDecideParams{RequestKey: "approve",
		ID: q.Approval.ID, Revision: q.Sequence, SHA256: q.Approval.SHA256, Decision: p.DecisionApprove}); err == nil {
		t.Fatal("the unpaired screen approved a held write")
	}
	storagecheck.OK(t, f.e.Cancel(id))
	remindSettled(t, f.ctx, f.e, id)
	data, err := os.ReadFile(target)
	storagecheck.OK(t, err)
	if string(data) != "old" {
		t.Fatalf("the protected file changed without the person: %q", data)
	}
}

func TestReminderRestartDoesNotRepeatARun(t *testing.T) {
	f := newRemindLife(t)
	now := f.now()
	daily := f.add(t, now, now.Add(-time.Minute), reminders.Daily)
	due, err := f.store.Due(now)
	storagecheck.OK(t, err)
	started, err := reminderStart(f.ctx, f.s, f.authority, due[0], now)
	storagecheck.OK(t, err)
	if started.run == "" {
		t.Fatalf("no run started: %+v", started)
	}
	remindSettled(t, f.ctx, f.e, started.run)
	storagecheck.OK(t, f.e.Close())
	storagecheck.OK(t, f.store.Close())
	f.open(t)
	f.sweep(t, f.runner(t))
	runs := f.reminderRuns(t)
	if len(runs) != 1 || runs[0].ID != started.run || f.entry(t, daily.ID).Last.Run != string(started.run) {
		t.Fatalf("after a restart: runs %+v, last %+v", runs, f.entry(t, daily.ID).Last)
	}
}

func TestReminderForAGoneClientRunsNothing(t *testing.T) {
	f := newRemindLife(t)
	now := f.now()
	daily := f.add(t, now, now.Add(-time.Minute), reminders.Daily)
	storagecheck.OK(t, f.authority.Revoke(f.operator, f.who.Descriptor().ID))
	f.sweep(t, f.runner(t))
	if n := len(f.reminderRuns(t)); n != 0 {
		t.Fatalf("a revoked client's reminder started %d runs", n)
	}
	if last := f.entry(t, daily.ID).Last; last == nil || last.Run != "" || last.Reason != ReminderClientGone {
		t.Fatalf("last firing = %+v", last)
	}
}

func TestReminderRunnerWakesOnChangeAndTimer(t *testing.T) {
	f := newRemindLife(t)
	armed, fire := make(chan time.Duration, 8), make(chan time.Time)
	r := f.runner(t)
	r.after = func(d time.Duration) (<-chan time.Time, func() bool) {
		armed <- d
		return fire, func() bool { return true }
	}
	now := f.now()
	f.add(t, now.Add(time.Hour), now, reminders.Daily)
	stop := r.start(f.ctx)
	defer stop()
	remindArmed := func(want time.Duration) {
		t.Helper()
		select {
		case d := <-armed:
			if d != want {
				t.Fatalf("armed for %v, want %v", d, want)
			}
		case <-f.ctx.Done():
			t.Fatalf("the timer was not armed for %v", want)
		}
	}
	remindArmed(time.Hour)
	once := f.add(t, now.Add(time.Minute), now, reminders.Once)
	remindArmed(time.Minute)
	if n := len(f.reminderRuns(t)); n != 0 {
		t.Fatalf("a reminder ran early: %d", n)
	}
	f.set(now.Add(time.Minute))
	changed := f.store.Changed()
	select {
	case fire <- f.now():
	case <-f.ctx.Done():
		t.Fatal("the runner stopped waiting on its timer")
	}
	select {
	case <-changed:
	case <-f.ctx.Done():
		t.Fatal("the timer did not fire the reminder")
	}
	stop()
	runs := f.reminderRuns(t)
	if len(runs) != 1 || runs[0].Request.Reminder.ID != once.ID {
		t.Fatalf("runs after the timer = %+v", runs)
	}
}
