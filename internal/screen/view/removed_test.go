package view

import (
	"fmt"
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestThreadRemovedLeavesTheViewAndIsKept(t *testing.T) {
	state := State{}
	if err := state.Apply(note("thread/updated", `{"seq":1,"thread":{"id":"a","workspace":"/w"}}`)); err != nil {
		t.Fatal(err)
	}
	if err := state.Apply(note("thread/removed", `{"seq":2,"thread":"a","state":"removed","until":"2026-03-09T09:00:00Z"}`)); err != nil {
		t.Fatal(err)
	}
	if _, ok := state.Threads["a"]; ok || len(state.Removed) != 1 || state.Removed[0].State != p.ThreadRemovedRemoved || state.Removed[0].Until == nil {
		t.Fatalf("after removal %+v", state)
	}
	if err := state.Apply(note("thread/updated", `{"seq":3,"thread":{"id":"a","workspace":"/w"}}`)); err != nil {
		t.Fatal(err)
	}
	if err := state.Apply(note("thread/removed", `{"seq":4,"thread":"a","state":"restored"}`)); err != nil {
		t.Fatal(err)
	}
	if _, ok := state.Threads["a"]; !ok || len(state.Removed) != 2 || state.Removed[1].Seq != 4 {
		t.Fatalf("after restore %+v", state)
	}
	for seq := 5; seq < 45; seq++ {
		if err := state.Apply(note("thread/removed", fmt.Sprintf(`{"seq":%d,"thread":"b","state":"deleted"}`, seq))); err != nil {
			t.Fatal(err)
		}
	}
	if len(state.Removed) != 32 || state.Removed[31].Seq != 44 {
		t.Fatalf("kept %d changes, last %d", len(state.Removed), state.Removed[len(state.Removed)-1].Seq)
	}
	snapshot := p.AttachResult{Mode: p.AttachSnapshot, Seq: 70, Incarnation: "next", Snapshot: &p.Snapshot{
		Removed: []p.ThreadRemoved{{Thread: "c", State: p.ThreadRemovedDeleted}, {Thread: "d", State: p.ThreadRemovedRemoved}}}}
	if err := state.Reset(snapshot); err != nil {
		t.Fatal(err)
	}
	if len(state.Removed) != 2 || state.Removed[0].Seq != 70 || state.Removed[1].Thread != "d" {
		t.Fatalf("from the snapshot %+v", state.Removed)
	}
}
