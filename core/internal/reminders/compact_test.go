package reminders_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/reminders"
)

func compactLog(t *testing.T, dir string, count int) (live, old, recent reminders.Entry, newest time.Time) {
	t.Helper()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	entry := func(id string, at time.Time) reminders.Entry {
		return reminders.Entry{ID: id, Workspace: remindWorkspace, Conversation: "thread-1", Words: "check " + id,
			First: at.Add(time.Hour), Zone: "Asia/Seoul", Recurrence: remindDaily, State: reminders.Active, Created: at, Next: at.Add(time.Hour)}
	}
	var lines []byte
	seq := 0
	write := func(change string, at time.Time, e reminders.Entry) {
		seq++
		raw, err := json.Marshal(map[string]any{"v": 1, "seq": seq, "change": change, "at": at, "entry": e})
		if err != nil {
			t.Fatal(err)
		}
		lines = append(append(lines, raw...), '\n')
	}
	live, old, recent = entry("rem-live", start), entry("rem-old", start), entry("rem-recent", start)
	write("added", start, live)
	write("added", start, old)
	write("added", start, recent)
	old.State = reminders.Cancelled
	write("cancelled", start.Add(time.Minute), old)
	at := start.Add(time.Minute)
	for seq < count-1 {
		at = at.Add(time.Minute)
		live.State = map[reminders.State]reminders.State{reminders.Active: reminders.Paused, reminders.Paused: reminders.Active}[live.State]
		write(map[reminders.State]string{reminders.Paused: "paused", reminders.Active: "resumed"}[live.State], at, live)
	}
	newest = start.Add(time.Minute + 40*24*time.Hour + time.Hour)
	if !at.Before(newest) {
		t.Fatalf("fixture toggles reach %v, past the newest change %v", at, newest)
	}
	recent.State = reminders.Cancelled
	write("cancelled", newest, recent)
	path := filepath.Join(dir, "reminders")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "reminders.jsonl"), lines, 0o600); err != nil {
		t.Fatal(err)
	}
	return live, old, recent, newest
}

func TestRemindersCompactionKeepsLiveEntries(t *testing.T) {
	dir := t.TempDir()
	live, old, recent, newest := compactLog(t, dir, 4096)
	s := remindOpen(t, dir)
	if n := remindLines(t, dir); n != 4096 {
		t.Fatalf("a log at the threshold was rewritten on open: %d lines", n)
	}
	before, err := s.List(remindWorkspace)
	if err != nil || len(before) != 1 || !reflect.DeepEqual(before[0], live) {
		t.Fatalf("before compaction: %+v %v", before, err)
	}
	added := remindAdd(t, s, remindDraft(newest.Add(time.Hour), remindOnce), newest.Add(time.Minute))
	if n := remindLines(t, dir); n != 3 {
		t.Fatalf("the 4097th record did not compact the log to its three kept entries: %d lines", n)
	}
	for i := range 2 {
		list, err := s.List(remindWorkspace)
		if err != nil || len(list) != 2 || !reflect.DeepEqual(list, []reminders.Entry{live, added}) {
			t.Fatalf("pass %d: live entries changed: %+v %v", i, list, err)
		}
		if e, err := s.Add(reminders.Draft{ID: recent.ID, Workspace: recent.Workspace, Conversation: recent.Conversation,
			Words: recent.Words, First: recent.First, Zone: recent.Zone, Recurrence: recent.Recurrence}, newest); err != nil ||
			e.State != reminders.Cancelled || remindLines(t, dir) != 3 {
			t.Fatalf("pass %d: a recently ended reminder was not kept as it was: %+v %v", i, e, err)
		}
		s = remindReopen(t, s, dir)
	}
	if e, err := s.Add(reminders.Draft{ID: old.ID, Workspace: old.Workspace, Conversation: old.Conversation,
		Words: "another request", First: newest.Add(time.Hour), Zone: old.Zone, Recurrence: old.Recurrence}, newest); err != nil || e.State != reminders.Active {
		t.Fatalf("the old ended reminder is still kept: %+v %v", e, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "reminders", "reminders.jsonl.compact")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("compaction left its temporary file: %v", err)
	}
}
