package reminders_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/reminders"
)

const remindWorkspace = "/work/invoice"

var (
	remindOnce  = reminders.Recurrence{Repeat: reminders.Once}
	remindDaily = reminders.Recurrence{Repeat: reminders.Daily}
)

func remindOpen(t *testing.T, dir string) *reminders.Store {
	t.Helper()
	s, err := reminders.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func remindReopen(t *testing.T, s *reminders.Store, dir string) *reminders.Store {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return remindOpen(t, dir)
}

func remindZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func remindDraft(first time.Time, repeat reminders.Recurrence) reminders.Draft {
	return reminders.Draft{Workspace: remindWorkspace, Conversation: "thread-1", Words: "send the quote",
		First: first, Zone: first.Location().String(), Recurrence: repeat}
}

func remindAdd(t *testing.T, s *reminders.Store, d reminders.Draft, now time.Time) reminders.Entry {
	t.Helper()
	e, err := s.Add(d, now)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func remindDue(t *testing.T, s *reminders.Store, now time.Time) map[string]int {
	t.Helper()
	due, err := s.Due(now)
	if err != nil {
		t.Fatal(err)
	}
	missed := map[string]int{}
	for _, d := range due {
		if _, twice := missed[d.Entry.ID]; twice {
			t.Fatalf("reminder %s is due twice", d.Entry.ID)
		}
		missed[d.Entry.ID] = d.Missed
	}
	return missed
}

func remindFire(t *testing.T, s *reminders.Store, id string, now time.Time) reminders.Entry {
	t.Helper()
	e, err := s.Fired(remindWorkspace, id, now, "run-"+id, "")
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestRemindersAddSurvivesReopen(t *testing.T) {
	dir, seoul := t.TempDir(), remindZone(t, "Asia/Seoul")
	first := time.Date(2026, 3, 3, 9, 0, 0, 0, seoul)
	s := remindOpen(t, dir)
	added := remindAdd(t, s, remindDraft(first, remindOnce), time.Date(2026, 3, 2, 18, 0, 0, 0, seoul))

	s = remindReopen(t, s, dir)
	list, err := s.List(remindWorkspace)
	if err != nil || len(list) != 1 || list[0] != added {
		t.Fatalf("reopen lost the reminder: %+v %v", list, err)
	}
	if e := list[0]; e.State != reminders.Active || !e.Next.Equal(first) || e.Zone != "Asia/Seoul" || !e.LastFired.IsZero() {
		t.Fatalf("stored reminder differs from the request: %+v", e)
	}
	if other, err := s.List("/work/other"); err != nil || len(other) != 0 {
		t.Fatalf("another workspace sees the reminder: %+v %v", other, err)
	}
	if info, err := os.Lstat(filepath.Join(dir, "reminders", "reminders.jsonl")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("reminder log mode: %v %v", info, err)
	}
	if _, err := s.Fired(remindWorkspace, added.ID, first.Add(-time.Minute), "run-early", ""); !errors.Is(err, reminders.ErrNotDue) {
		t.Fatalf("an early fire was accepted: %v", err)
	}
	if done := remindFire(t, s, added.ID, first.Add(time.Minute)); done.State != reminders.Done {
		t.Fatalf("a once reminder did not end when it fired: %+v", done)
	}
	s = remindReopen(t, s, dir)
	if list, err := s.List(remindWorkspace); err != nil || len(list) != 0 {
		t.Fatalf("a done reminder is still listed after reopen: %+v %v", list, err)
	}
	if due := remindDue(t, s, first.AddDate(1, 0, 0)); len(due) != 0 {
		t.Fatalf("a done reminder came due again: %v", due)
	}
}

func TestRemindersThreeMissedDailyComeDueOnce(t *testing.T) {
	dir, seoul := t.TempDir(), remindZone(t, "Asia/Seoul")
	s := remindOpen(t, dir)
	e := remindAdd(t, s, remindDraft(time.Date(2026, 3, 2, 9, 0, 0, 0, seoul), remindDaily),
		time.Date(2026, 3, 1, 20, 0, 0, 0, seoul))

	s = remindReopen(t, s, dir)
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, seoul)
	for range 2 {
		if due := remindDue(t, s, now); len(due) != 1 || due[e.ID] != 3 {
			t.Fatalf("three missed days did not make one due item with missed 3: %v", due)
		}
	}
	fired := remindFire(t, s, e.ID, now)
	if !fired.Next.Equal(time.Date(2026, 3, 5, 9, 0, 0, 0, seoul)) || !fired.LastFired.Equal(now) {
		t.Fatalf("firing did not move to the next day: %+v", fired)
	}
	if due := remindDue(t, s, now); len(due) != 0 {
		t.Fatalf("a fired reminder is still due: %v", due)
	}
	s = remindReopen(t, s, dir)
	if due := remindDue(t, s, now); len(due) != 0 {
		t.Fatalf("missed occurrences came back after reopen: %v", due)
	}
	if due := remindDue(t, s, time.Date(2026, 3, 5, 9, 0, 0, 0, seoul)); due[e.ID] != 1 {
		t.Fatalf("the next day is not due once: %v", due)
	}
}

func TestRemindersPauseAndCancelSurviveReopen(t *testing.T) {
	dir, seoul := t.TempDir(), remindZone(t, "Asia/Seoul")
	now := time.Date(2026, 3, 1, 20, 0, 0, 0, seoul)
	s := remindOpen(t, dir)
	draft := remindDraft(time.Date(2026, 3, 2, 9, 0, 0, 0, seoul), remindDaily)
	keep := remindAdd(t, s, draft, now)
	draft.Words = "check the build"
	drop := remindAdd(t, s, draft, now)
	if e, err := s.Pause(remindWorkspace, keep.ID, now); err != nil || e.State != reminders.Paused {
		t.Fatalf("pause: %+v %v", e, err)
	}
	if e, err := s.Cancel(remindWorkspace, drop.ID, now); err != nil || e.State != reminders.Cancelled {
		t.Fatalf("cancel: %+v %v", e, err)
	}

	s = remindReopen(t, s, dir)
	list, err := s.List(remindWorkspace)
	if err != nil || len(list) != 1 || list[0].ID != keep.ID || list[0].State != reminders.Paused {
		t.Fatalf("pause or cancel did not survive reopen: %+v %v", list, err)
	}
	later := time.Date(2026, 3, 6, 10, 0, 0, 0, seoul)
	if due := remindDue(t, s, later); len(due) != 0 {
		t.Fatalf("a paused or cancelled reminder came due: %v", due)
	}
	if _, err := s.Resume(remindWorkspace, drop.ID, later); !errors.Is(err, reminders.ErrState) {
		t.Fatalf("a cancelled reminder was resumed: %v", err)
	}
	if _, err := s.Pause("/work/other", keep.ID, later); !errors.Is(err, reminders.ErrNotFound) {
		t.Fatalf("another workspace paused the reminder: %v", err)
	}
	resumed, err := s.Resume(remindWorkspace, keep.ID, later)
	if err != nil || resumed.State != reminders.Active || !resumed.Next.Equal(time.Date(2026, 3, 7, 9, 0, 0, 0, seoul)) {
		t.Fatalf("resume did not skip the paused days: %+v %v", resumed, err)
	}
	s = remindReopen(t, s, dir)
	if list, err := s.List(remindWorkspace); err != nil || len(list) != 1 || list[0] != resumed {
		t.Fatalf("resume did not survive reopen: %+v %v", list, err)
	}
	if due := remindDue(t, s, resumed.Next); due[keep.ID] != 1 {
		t.Fatalf("the resumed reminder is not due once: %v", due)
	}
}

func TestRemindersWeeklyAndEveryMinutes(t *testing.T) {
	dir, seoul := t.TempDir(), remindZone(t, "Asia/Seoul")
	now := time.Date(2026, 3, 1, 20, 0, 0, 0, seoul)
	s := remindOpen(t, dir)
	weekly := remindAdd(t, s, remindDraft(time.Date(2026, 3, 2, 9, 0, 0, 0, seoul),
		reminders.Recurrence{Repeat: reminders.Weekly}), now)
	every := remindAdd(t, s, remindDraft(time.Date(2026, 3, 2, 10, 0, 0, 0, seoul),
		reminders.Recurrence{Repeat: reminders.EveryMinutes, Minutes: 30}), now)
	for _, bad := range []reminders.Recurrence{{Repeat: reminders.EveryMinutes, Minutes: reminders.MinEveryMinutes - 1},
		{Repeat: reminders.Daily, Minutes: 30}, {Repeat: "hourly"}} {
		if _, err := s.Add(remindDraft(time.Date(2026, 3, 2, 9, 0, 0, 0, seoul), bad), now); !errors.Is(err, reminders.ErrInvalid) {
			t.Fatalf("recurrence %+v was accepted: %v", bad, err)
		}
	}

	s = remindReopen(t, s, dir)
	morning := time.Date(2026, 3, 2, 11, 15, 0, 0, seoul)
	if due := remindDue(t, s, morning); len(due) != 2 || due[weekly.ID] != 1 || due[every.ID] != 3 {
		t.Fatalf("weekly or every-30-minutes counted wrong: %v", due)
	}
	if next := remindFire(t, s, weekly.ID, morning).Next; !next.Equal(time.Date(2026, 3, 9, 9, 0, 0, 0, seoul)) {
		t.Fatalf("weekly did not move one week: %v", next)
	}
	if next := remindFire(t, s, every.ID, morning).Next; !next.Equal(time.Date(2026, 3, 2, 11, 30, 0, 0, seoul)) {
		t.Fatalf("every-30-minutes did not move to the next slot: %v", next)
	}
	s = remindReopen(t, s, dir)
	twoWeeks := time.Date(2026, 3, 16, 11, 15, 0, 0, seoul)
	if due := remindDue(t, s, twoWeeks); due[weekly.ID] != 2 || due[every.ID] != 14*48 {
		t.Fatalf("missed weekly or every-30-minutes occurrences counted wrong: %v", due)
	}
	if next := remindFire(t, s, weekly.ID, twoWeeks).Next.In(seoul); next.Weekday() != time.Monday || next.Day() != 23 || next.Hour() != 9 {
		t.Fatalf("weekly left its day or hour: %v", next)
	}
}

func TestRemindersDaylightSavingKeepsNineOClock(t *testing.T) {
	dir, ny := t.TempDir(), remindZone(t, "America/New_York")
	s := remindOpen(t, dir)
	daily := remindAdd(t, s, remindDraft(time.Date(2026, 3, 6, 9, 0, 0, 0, ny), remindDaily),
		time.Date(2026, 3, 5, 12, 0, 0, 0, ny))
	weekly := remindAdd(t, s, remindDraft(time.Date(2026, 10, 26, 9, 0, 0, 0, ny),
		reminders.Recurrence{Repeat: reminders.Weekly}), time.Date(2026, 3, 5, 12, 0, 0, 0, ny))

	for day := 6; day <= 9; day++ {
		at := time.Date(2026, 3, day, 9, 0, 0, 0, ny)
		next := remindFire(t, s, daily.ID, at).Next
		if local := next.In(ny); local.Day() != day+1 || local.Hour() != 9 || local.Minute() != 0 {
			t.Fatalf("daily left 9:00 after day %d: %v", day, local)
		}
		if day == 7 && next.Sub(at) != 23*time.Hour {
			t.Fatalf("the spring-forward day did not shorten the gap: %v", next.Sub(at))
		}
	}
	s = remindReopen(t, s, dir)
	if due := remindDue(t, s, time.Date(2026, 3, 12, 9, 30, 0, 0, ny)); due[daily.ID] != 3 {
		t.Fatalf("missed days after the change counted wrong: %v", due)
	}
	at := time.Date(2026, 10, 26, 9, 0, 0, 0, ny)
	next := remindFire(t, s, weekly.ID, at).Next
	if local := next.In(ny); local.Day() != 2 || local.Hour() != 9 || next.Sub(at) != 7*24*time.Hour+time.Hour {
		t.Fatalf("weekly left 9:00 across the fall-back change: %v", local)
	}
}

func TestRemindersBoundLiveEntriesPerWorkspace(t *testing.T) {
	seoul := remindZone(t, "Asia/Seoul")
	now := time.Date(2026, 3, 1, 20, 0, 0, 0, seoul)
	s := remindOpen(t, t.TempDir())
	draft := remindDraft(time.Date(2026, 3, 2, 9, 0, 0, 0, seoul), remindDaily)
	var first reminders.Entry
	for i := range reminders.MaxLive {
		e := remindAdd(t, s, draft, now)
		if i == 0 {
			first = e
		}
	}
	if _, err := s.Pause(remindWorkspace, first.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(draft, now); !errors.Is(err, reminders.ErrLimit) {
		t.Fatalf("the bound did not hold with a paused reminder among the live ones: %v", err)
	}
	other := draft
	other.Workspace = "/work/other"
	remindAdd(t, s, other, now)
	if _, err := s.Cancel(remindWorkspace, first.ID, now); err != nil {
		t.Fatal(err)
	}
	remindAdd(t, s, draft, now)
}

func TestRemindersReplayRefusesAResurrectedReminder(t *testing.T) {
	dir, seoul := t.TempDir(), remindZone(t, "Asia/Seoul")
	now := time.Date(2026, 3, 1, 20, 0, 0, 0, seoul)
	s := remindOpen(t, dir)
	e := remindAdd(t, s, remindDraft(time.Date(2026, 3, 2, 9, 0, 0, 0, seoul), remindDaily), now)
	if _, err := s.Cancel(remindWorkspace, e.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "reminders", "reminders.jsonl")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	resurrect := map[string]any{"v": 1, "seq": 3, "change": "resumed", "at": now.UTC(), "entry": e}
	line, err := json.Marshal(resurrect)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(append(raw, line...), '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := reminders.Open(dir); !errors.Is(err, reminders.ErrState) {
		if s != nil {
			_ = s.Close()
		}
		t.Fatalf("a cancelled reminder came back on replay: %v", err)
	}
}

func TestConversationKeepsEndedReminders(t *testing.T) {
	s := remindOpen(t, t.TempDir())
	now := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	done := remindAdd(t, s, remindDraft(now, remindOnce), now.Add(-2*time.Hour))
	live := remindAdd(t, s, remindDraft(now.Add(time.Hour), remindDaily), now.Add(-time.Hour))
	other := remindDraft(now, remindOnce)
	other.Conversation = "thread-2"
	remindAdd(t, s, other, now.Add(-time.Hour))
	if _, err := s.Fired(remindWorkspace, done.ID, now, "", "client_gone"); err != nil {
		t.Fatal(err)
	}
	listed, err := s.List(remindWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Conversation(remindWorkspace, "thread-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 || len(got) != 2 || got[0].ID != done.ID || got[0].State != reminders.Done ||
		got[0].Last == nil || got[0].Last.Reason != "client_gone" || got[1].ID != live.ID {
		t.Fatalf("listed %d live; conversation = %+v", len(listed), got)
	}
	if none, err := s.Conversation("/work/other", "thread-1"); err != nil || len(none) != 0 {
		t.Fatalf("another workspace = %+v, %v", none, err)
	}
}
