package service

import (
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/removal"
)

func TestRemovalArmsOneTimerForTheEarliestDeletion(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	reg, err := removal.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	now := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	for _, r := range []removal.Record{
		{Version: 1, ID: "late", State: removal.Removed, Thread: "a", Until: now.Add(3 * time.Hour), At: now},
		{Version: 1, ID: "early", State: removal.Removed, Thread: "b", Until: now.Add(time.Hour), At: now},
		{Version: 1, ID: "gone", State: removal.Deleted, Thread: "c", Until: now.Add(time.Minute), At: now},
	} {
		if err := reg.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	var armed []time.Duration
	s := &ThreadRemoval{Registry: reg, Now: func() time.Time { return now },
		after: func(d time.Duration, _ func()) func() bool {
			armed = append(armed, d)
			return func() bool { return true }
		}}
	if err := s.armLocked(); err != nil || len(armed) != 0 {
		t.Fatalf("armed before Start: %v %v", armed, err)
	}
	stop := s.Start(t.Context())
	defer stop()
	if len(armed) != 1 || armed[0] != time.Hour {
		t.Fatalf("armed %v", armed)
	}
}
