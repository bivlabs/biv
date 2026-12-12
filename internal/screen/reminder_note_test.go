package screen

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
	"github.com/bivlabs/biv/internal/screen/parts"
	"github.com/charmbracelet/x/ansi"
)

var reminderNoteNow = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)

type reminderNoteFake struct {
	folderHistory
	available bool
	asked     []p.ThreadRemindersParams
	answers   []p.ThreadRemindersResult
}

func (f *reminderNoteFake) ReminderNoteAvailable() bool { return f.available }

func (f *reminderNoteFake) ReadReminders(_ context.Context, q p.ThreadRemindersParams) (p.ThreadRemindersResult, error) {
	f.asked = append(f.asked, q)
	if len(f.answers) == 0 {
		return p.ThreadRemindersResult{Through: reminderNoteNow, Fired: []p.ReminderFired{}}, nil
	}
	r := f.answers[0]
	f.answers = f.answers[1:]
	return r, nil
}

func reminderNoteFixture(t *testing.T, available bool) (*reminderNoteFake, Options) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BIV_SCREEN", "")
	t.Setenv("BIV_MOTION", "off")
	folder := t.TempDir()
	row := p.Thread{ID: "t1", Workspace: folder, Turns: 2, LastState: p.TurnCompleted, UpdatedAt: reminderNoteNow.Add(-time.Hour)}
	turn := func(id p.TurnID, item p.ItemID) p.Turn {
		return p.Turn{ID: id, Thread: "t1", State: p.TurnCompleted, Items: []p.Item{{ID: item, Turn: id, Kind: p.ItemMessage,
			Role: p.RoleBiv, State: p.ItemCompleted, Text: string(item)}}}
	}
	fake := &reminderNoteFake{available: available}
	fake.rows = []p.Thread{row}
	fake.history = map[p.ThreadID]p.ThreadReadResult{"t1": {Thread: row, Turns: []p.Turn{turn("mine", "said"), turn("ran", "ran-said")}}}
	return fake, Options{Workspace: folder, DraftDir: t.TempDir(), Language: "en", Zone: time.UTC, Clock: func() time.Time { return reminderNoteNow }}
}

func reminderNoteLaunch(t *testing.T, fake *reminderNoteFake, opts Options) *Model {
	t.Helper()
	m := New(opts, nil)
	m.threads = fake
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if err := selectConversation(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	return m
}

func reminderNoteNotRun(id string) p.ReminderFired {
	return p.ReminderFired{Reminder: id, Due: reminderNoteNow.Add(-2 * time.Hour), Missed: 1, Outcome: p.ReminderNotRun, Reason: p.ReminderSignIn}
}

func TestReminderNoteMapsEveryOutcomeAndReason(t *testing.T) {
	fake, opts := reminderNoteFixture(t, true)
	due := reminderNoteNow.Add(-2 * time.Hour)
	notRun := func(id string, reason p.ReminderReason) p.ReminderFired {
		return p.ReminderFired{Reminder: id, Due: due, Missed: 1, Outcome: p.ReminderNotRun, Reason: reason}
	}
	fake.answers = []p.ThreadRemindersResult{{Through: reminderNoteNow, Fired: []p.ReminderFired{
		{Reminder: "a", Text: "water the plants", Due: due, Missed: 1, Outcome: p.ReminderRan, Turn: "later-1"},
		{Reminder: "b", Text: "send the report", Due: due, Missed: 3, Outcome: p.ReminderLate, Turn: "later-2"},
		{Reminder: "c", Text: "update the shop", Due: due, Missed: 1, Outcome: p.ReminderHeld, Turn: "later-3"},
		notRun("d", p.ReminderNotAllowed), notRun("e", p.ReminderSignIn), notRun("f", p.ReminderError), notRun("g", "a_later_reason"),
		{Reminder: "h", Due: due, Missed: 1, Outcome: "a_later_outcome"},
	}}}
	m := reminderNoteLaunch(t, fake, opts)
	want := []parts.ReminderNoteItem{
		{Text: "water the plants", Due: due, Missed: 1, Outcome: parts.ReminderRan},
		{Text: "send the report", Due: due, Missed: 3, Outcome: parts.ReminderLate},
		{Text: "update the shop", Due: due, Missed: 1, Outcome: parts.ReminderHeld},
		{Due: due, Missed: 1, Outcome: parts.ReminderNotRun, Reason: parts.ReminderReasonNotAllowed},
		{Due: due, Missed: 1, Outcome: parts.ReminderNotRun, Reason: parts.ReminderReasonSignIn},
		{Due: due, Missed: 1, Outcome: parts.ReminderNotRun, Reason: parts.ReminderReasonError},
		{Due: due, Missed: 1, Outcome: parts.ReminderNotRun, Reason: parts.ReminderReasonError},
	}
	if got := slot[reminderNoteSlot](m).items; !slices.Equal(got, want) {
		t.Fatalf("items = %+v\nwant %+v", got, want)
	}
	if len(fake.asked) != 1 || fake.asked[0].Thread != "t1" || fake.asked[0].Since != nil {
		t.Fatalf("asked %+v", fake.asked)
	}
	f := m.frame
	f.Width = 80
	rows := parts.ReminderNote(f, parts.ReminderNoteState{Items: want, Now: reminderNoteNow})
	for i, row := range rows {
		rows[i] = strings.TrimPrefix(row, "  ")
	}
	if start := startRows(m, 80); len(rows) == 0 || len(start) < len(rows) || !slices.Equal(start[len(start)-len(rows):], rows) {
		t.Fatalf("start rows %q do not end with the note %q", start, rows)
	}
}

func TestReminderNotePrintsOncePerReturn(t *testing.T) {
	fake, opts := reminderNoteFixture(t, true)
	fake.answers = []p.ThreadRemindersResult{{Through: reminderNoteNow, Fired: []p.ReminderFired{reminderNoteNotRun("a")}}}
	synctest.Test(t, func(t *testing.T) {
		m := reminderNoteLaunch(t, fake, opts)
		want := reminderNoteRows(m, m.frame.Width)
		if len(want) == 0 {
			t.Fatal("no note on return")
		}
		m.printing = true
		m.commitFinished()
		m.Update(m.live)
		m.commitFinished()
		m.Update(conn.Event{Disconnected: conn.ErrDisconnected})
		_, cmd := m.Update(conn.Event{Attach: &p.AttachResult{Mode: p.AttachSnapshot, Seq: 1, Incarnation: "after", Snapshot: &p.Snapshot{}}})
		reply, ok := eraseRefreshReply(cmd)
		if !ok {
			t.Fatal("the reconnect did not read the open conversation again")
		}
		m.Update(reply)
		m.commitFinished()
		count := 0
		for i := range m.printQueue {
			if slices.Equal(m.printQueue[i:min(len(m.printQueue), i+len(want))], want) {
				count++
			}
		}
		if count != 1 || len(fake.asked) != 1 || len(reminderNoteRows(m, m.frame.Width)) != 0 {
			t.Fatalf("printed %d times after a replay and a reconnect; asked %d times", count, len(fake.asked))
		}
	})
}

func TestReminderNoteNextReturnStartsAtThrough(t *testing.T) {
	fake, opts := reminderNoteFixture(t, true)
	first := reminderNoteNow.Add(-time.Minute)
	fake.answers = []p.ThreadRemindersResult{{Through: first, Fired: []p.ReminderFired{reminderNoteNotRun("a")}}}
	m := reminderNoteLaunch(t, fake, opts)
	m.Update(conversationCall(m, "open", "t1")())
	if len(fake.asked) != 2 || fake.asked[1].Since == nil || !fake.asked[1].Since.Equal(first) {
		t.Fatalf("the second return asked %+v", fake.asked)
	}
	if rows := reminderNoteRows(m, 80); len(rows) != 0 {
		t.Fatalf("a return with nothing new shows %q", rows)
	}
	m.Update(conversationCall(m, "refresh", "t1")())
	if len(fake.asked) != 2 {
		t.Fatalf("a refresh asked again: %+v", fake.asked)
	}
	reminderNoteLaunch(t, fake, opts)
	if len(fake.asked) != 3 || fake.asked[2].Since == nil || !fake.asked[2].Since.Equal(reminderNoteNow) {
		t.Fatalf("a new start of Biv asked %+v", fake.asked)
	}
}

func TestReminderNoteMarkUnreadable(t *testing.T) {
	fake, opts := reminderNoteFixture(t, true)
	file, err := draftFile(opts.DraftDir, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(opts.DraftDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file+".reminders", []byte("not a time"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := reminderNoteLaunch(t, fake, opts)
	data, err := os.ReadFile(file + ".reminders")
	if len(fake.asked) != 1 || fake.asked[0].Since != nil || m.notice == "" || err != nil || string(data) != reminderNoteNow.Format(time.RFC3339Nano) {
		t.Fatalf("asked %+v, notice %q, mark %q (%v)", fake.asked, m.notice, data, err)
	}
}

func TestReminderNoteLeavesOutTurnsAlreadySeen(t *testing.T) {
	fake, opts := reminderNoteFixture(t, true)
	seen := New(Options{Thread: "t1", Workspace: opts.Workspace, DraftDir: opts.DraftDir}, nil)
	attachHistory(seen, fake.history["t1"])
	remember(seen, "ran-said")
	due := reminderNoteNow.Add(-2 * time.Hour)
	fake.answers = []p.ThreadRemindersResult{{Through: reminderNoteNow, Fired: []p.ReminderFired{
		{Reminder: "a", Due: due, Missed: 1, Outcome: p.ReminderRan, Turn: "ran"},
		{Reminder: "b", Due: due, Missed: 2, Outcome: p.ReminderLate, Turn: "later"},
	}}}
	m := reminderNoteLaunch(t, fake, opts)
	want := []parts.ReminderNoteItem{{Due: due, Missed: 2, Outcome: parts.ReminderLate}}
	if got := slot[reminderNoteSlot](m).items; !slices.Equal(got, want) {
		t.Fatalf("items = %+v, want only the unseen turn", got)
	}
}

func TestReminderNoteCountsRepeatsAndRecovery(t *testing.T) {
	due := reminderNoteNow.Add(-2 * time.Hour)
	for _, lang := range []string{"en", "ko"} {
		t.Run(lang, func(t *testing.T) {
			fake, opts := reminderNoteFixture(t, true)
			opts.Language = lang
			fake.answers = []p.ThreadRemindersResult{{Through: reminderNoteNow, Fired: []p.ReminderFired{
				{Reminder: "a", Text: "back up the photos", Due: due, Missed: 1, Outcome: p.ReminderNotRun, Reason: p.ReminderSignIn, Repeats: 3},
				{Reminder: "b", Text: "send the report", Due: due, Missed: 1, Outcome: p.ReminderRan, Turn: "later-1", RecoveredAfter: 3},
				{Reminder: "c", Text: "tidy the inbox", Due: due, Missed: 2, Outcome: p.ReminderLate, Turn: "later-2", RunFailed: true, Reason: p.ReminderSignIn, Repeats: 2},
				{Reminder: "d", Text: "water the plants", Due: due, Missed: 1, Outcome: p.ReminderHeld, Turn: "later-3", RunFailed: true},
			}}}
			m := reminderNoteLaunch(t, fake, opts)
			want := []parts.ReminderNoteItem{
				{Text: "back up the photos", Due: due, Missed: 1, Outcome: parts.ReminderNotRun, Reason: parts.ReminderReasonSignIn, Repeats: 3},
				{Text: "send the report", Due: due, Missed: 1, Outcome: parts.ReminderRan, RecoveredAfter: 3},
				{Text: "tidy the inbox", Due: due, Missed: 2, Outcome: parts.ReminderFailed, Reason: parts.ReminderReasonSignIn, Repeats: 2},
				{Text: "water the plants", Due: due, Missed: 1, Outcome: parts.ReminderHeld},
			}
			if got := slot[reminderNoteSlot](m).items; !slices.Equal(got, want) {
				t.Fatalf("items = %+v\nwant %+v", got, want)
			}
			checkGolden(t, "reminder-note-counts-"+lang+"-80", ansi.Strip(strings.Join(startRows(m, 80), "\n")))
		})
	}
}

func TestReminderNoteNeedsTheFeature(t *testing.T) {
	fake, opts := reminderNoteFixture(t, false)
	fake.answers = []p.ThreadRemindersResult{{Through: reminderNoteNow, Fired: []p.ReminderFired{reminderNoteNotRun("a")}}}
	m := reminderNoteLaunch(t, fake, opts)
	if len(fake.asked) != 0 || len(reminderNoteRows(m, 80)) != 0 {
		t.Fatalf("an engine without the feature was asked %d times", len(fake.asked))
	}
}
