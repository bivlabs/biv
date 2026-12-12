package rpc

import (
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestSnapshotNamesWhatWasRemovedOrDeleted(t *testing.T) {
	v := newView("start", nil)
	RecordThreadRemovals(v, []p.ThreadRemoved{{Thread: "old", State: p.ThreadRemovedDeleted}, {Thread: "kept", State: p.ThreadRemovedRemoved}})
	for _, n := range []p.ThreadRemoved{{Thread: "kept", State: p.ThreadRemovedRestored}, {Thread: "new", State: p.ThreadRemovedRemoved}} {
		var restored *p.Thread
		if n.State == p.ThreadRemovedRestored {
			restored = &p.Thread{ID: n.Thread}
		}
		if err := PublishThreadRemoved(v, n, restored); err != nil {
			t.Fatal(err)
		}
	}
	s := v.snapshotLocked()
	var got []string
	for _, n := range s.Removed {
		got = append(got, string(n.Thread)+":"+string(n.State))
		if n.Seq != 0 {
			t.Fatalf("a snapshot entry carries sequence %d", n.Seq)
		}
	}
	if !slices.Equal(got, []string{"new:removed", "old:deleted"}) || !slices.ContainsFunc(s.Threads, func(th p.Thread) bool { return th.ID == "kept" }) {
		t.Fatalf("snapshot removed %v, threads %+v", got, s.Threads)
	}
}

func TestLeaveMarkStaysOnTheThreadAcrossUpdates(t *testing.T) {
	v := newView("start", nil)
	v.index.threads["a"] = &p.Thread{ID: "a"}
	if err := publishThreadLeave(v, "a", true); err != nil {
		t.Fatal(err)
	}
	if err := publishThreadLeave(v, "gone", true); err != nil {
		t.Fatal(err)
	}
	v.index.label("a", "Shop page", time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC))
	threads := v.snapshotLocked().Threads
	if len(threads) != 1 || !threads[0].RemoveOnLeave || threads[0].Title != "Shop page" {
		t.Fatalf("snapshot threads %+v", threads)
	}
	if err := publishThreadLeave(v, "a", false); err != nil || v.snapshotLocked().Threads[0].RemoveOnLeave {
		t.Fatalf("unmarked: %v", err)
	}
}

func TestLeaveSettledToldOnlyWhenARunStops(t *testing.T) {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	done := core.Run{ID: "done", SessionID: "left", SessionIndex: 1, State: core.Completed, Sequence: 1, CreatedAt: at, UpdatedAt: at,
		Request: core.Request{Workspace: "/ws"}}
	busy := core.Run{ID: "busy", SessionID: "open", SessionIndex: 1, State: core.Running, Sequence: 1, CreatedAt: at, UpdatedAt: at,
		Request: core.Request{Workspace: "/ws"}}
	v := newView("start", nil)
	var told []p.ThreadID
	v.settled = func(id p.ThreadID) { told = append(told, id) }
	c := consumer{v: v, source: memoryExtractionSource{done, busy}, lang: present.English,
		itemKind: func(string) p.ItemKind { return "" }, cursor: map[core.RunID]uint64{}, active: map[core.RunID]*present.Run{}}
	if err := c.consume(t.Context(), map[core.RunID]core.CommitMark{"done": {Through: 1}, "busy": {Through: 1}}, true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(told, []p.ThreadID{"left"}) {
		t.Fatalf("told %v", told)
	}
}
