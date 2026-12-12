package reminders_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/reminders"
)

func remindLines(t *testing.T, dir string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "reminders", "reminders.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Count(raw, []byte("\n"))
}

func TestRemindersAddWithIDAddsOnce(t *testing.T) {
	dir := t.TempDir()
	s := remindOpen(t, dir)
	now := time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC)
	d := remindDraft(time.Date(2026, 12, 8, 9, 0, 0, 0, remindZone(t, "Asia/Seoul")), remindOnce)
	d.ID = "rem-replayed"
	first := remindAdd(t, s, d, now)
	if first.ID != d.ID {
		t.Fatalf("id = %q", first.ID)
	}
	again := remindAdd(t, s, d, now.Add(48*time.Hour))
	if again != first || remindLines(t, dir) != 1 {
		t.Fatalf("replay = %+v, lines = %d", again, remindLines(t, dir))
	}
	if _, err := s.Cancel(remindWorkspace, d.ID, now); err != nil {
		t.Fatal(err)
	}
	s = remindReopen(t, s, dir)
	if e := remindAdd(t, s, d, now); e.State != reminders.Cancelled || remindLines(t, dir) != 2 {
		t.Fatalf("replay after cancel = %+v, lines = %d", e, remindLines(t, dir))
	}
	other := d
	other.Words = "something else"
	if _, err := s.Add(other, now); !errors.Is(err, reminders.ErrInvalid) || remindLines(t, dir) != 2 {
		t.Fatalf("a taken ID with another request: %v", err)
	}
}
