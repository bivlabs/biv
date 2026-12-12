package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/reminders"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func (f *remindLife) notes(t *testing.T, since *time.Time) p.ThreadRemindersResult {
	t.Helper()
	f.s.Reminders = f.store
	out, err := ThreadReminders{Threads: f.s, Now: f.now}.Read(f.ctx, f.who, p.ThreadRemindersParams{Thread: f.thread, Since: since})
	storagecheck.OK(t, err)
	if !out.Through.Equal(f.now()) {
		t.Fatalf("through = %v, want the engine's clock %v", out.Through, f.now())
	}
	return out
}

func (f *remindLife) refuse(t *testing.T, at time.Time, reason string) reminders.Entry {
	t.Helper()
	e := f.add(t, at, at.Add(-time.Minute), reminders.Once)
	_, err := f.store.Fired(f.ws, e.ID, at, "", reason)
	storagecheck.OK(t, err)
	return e
}

func TestReminderNoteMapsEveryOutcomeAndReason(t *testing.T) {
	f := newRemindLife(t)
	base := f.now()
	at := base.Add(2 * time.Hour)
	f.set(at)
	reasons := map[string]p.ReminderReason{ReminderClientGone: p.ReminderNotAllowed, ReminderSignInRequired: p.ReminderSignIn,
		ReminderConversationGone: p.ReminderError, ReminderConversationLegacy: p.ReminderError, ReminderRefused: p.ReminderError,
		"a_later_reason": p.ReminderError}
	type want struct {
		outcome p.ReminderOutcome
		reason  p.ReminderReason
		missed  int
		run     bool
	}
	wants := map[string]want{}
	for reason, mapped := range reasons {
		wants[f.refuse(t, at, reason).ID] = want{p.ReminderNotRun, mapped, 1, false}
	}
	wants[f.add(t, at, base, reminders.Once).ID] = want{p.ReminderRan, "", 1, true}
	wants[f.add(t, base.Add(-2*time.Minute), base.Add(-3*time.Minute), reminders.Once).ID] = want{p.ReminderLate, "", 1, true}
	wants[f.add(t, at.Add(-49*time.Hour), at.Add(-50*time.Hour), reminders.Daily).ID] = want{p.ReminderLate, "", 3, true}
	r := f.runner(t)
	for range 4 {
		f.sweep(t, r)
		f.reminderRuns(t)
	}
	if n := len(f.reminderRuns(t)); n != 3 {
		t.Fatalf("reminder runs = %d, want 3", n)
	}
	got := f.notes(t, nil)
	if len(got.Fired) != len(wants) {
		t.Fatalf("fired = %+v, want %d", got.Fired, len(wants))
	}
	for i, fired := range got.Fired {
		w := wants[fired.Reminder]
		if fired.Outcome != w.outcome || fired.Reason != w.reason || fired.Missed != w.missed || (fired.Turn != "") != w.run || fired.Text != "check the build" {
			t.Errorf("reminder %s = %+v, want %+v", fired.Reminder, fired, w)
		}
		if i > 0 && fired.Due.Before(got.Fired[i-1].Due) {
			t.Errorf("fired out of due order: %+v", got.Fired)
		}
	}
}

func TestReminderNoteStartsWhereThePersonLastLooked(t *testing.T) {
	f := newRemindLife(t)
	base := f.now()
	f.refuse(t, base.Add(-time.Hour), ReminderClientGone)
	at := base.Add(2 * time.Hour)
	f.set(at)
	later := f.refuse(t, at, ReminderSignInRequired)
	before, after := at.Add(-time.Second), at
	for name, c := range map[string]struct {
		since *time.Time
		n     int
	}{"no mark": {nil, 1}, "mark before": {&before, 1}, "mark at the firing": {&after, 0}} {
		got := f.notes(t, c.since).Fired
		if len(got) != c.n || c.n == 1 && got[0].Reminder != later.ID {
			t.Errorf("%s: fired %+v, want %d after the person's turn", name, got, c.n)
		}
	}
}

func TestReminderNoteHoldsARunThatWaitsForTheYes(t *testing.T) {
	f := newRemindLife(t)
	t.Setenv("HOME", f.ws)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(f.ws, ".config"))
	storagecheck.OK(t, os.WriteFile(filepath.Join(f.ws, ".zshrc"), []byte("old"), 0o600))
	f.backend.write.Store(true)
	at := time.Now().UTC().Add(time.Second)
	f.set(at)
	f.add(t, at, at.Add(-time.Minute), reminders.Once)
	f.sweep(t, f.runner(t))
	var id core.RunID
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
	got := f.notes(t, nil).Fired
	if len(got) != 1 || got[0].Outcome != p.ReminderHeld || got[0].Turn != p.TurnID(id) {
		t.Fatalf("a held run is noted as %+v", got)
	}
}
