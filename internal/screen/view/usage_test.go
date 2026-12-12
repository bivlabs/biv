package view

import (
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestLiveReadingsReplaceSnapshotUntilNextCut(t *testing.T) {
	var s State
	if err := s.Reset(p.AttachResult{Mode: p.AttachSnapshot, Incarnation: "first", Seq: 1, Snapshot: &p.Snapshot{
		Quota: []p.QuotaWindow{{Provider: "old"}}, Computer: &p.Computer{Available: true, Active: true},
	}}); err != nil {
		t.Fatal(err)
	}
	apply := func(method, params string) {
		t.Helper()
		if err := s.Apply(note(method, params)); err != nil {
			t.Fatal(err)
		}
	}
	apply("quota/updated", `{"seq":2,"windows":[{"provider":"new","window":"five_hour","used_percent":88,"remaining_percent":12}]}`)
	apply("computer/updated", `{"seq":3,"computer":{"available":true,"paused":true}}`)
	apply("computer/updated", `{"seq":1,"computer":{"active":true}}`)
	if len(s.Quota) != 1 || s.Quota[0].Provider != "new" || s.Quota[0].RemainingPercent == nil || *s.Quota[0].RemainingPercent != 12 ||
		s.Computer == nil || s.Computer.Active || !s.Computer.Available || !s.Computer.Paused {
		t.Fatalf("latest readings not authoritative: %+v", s)
	}
	apply("quota/updated", `{"seq":4,"windows":[]}`)
	apply("item/completed", `{"seq":5,"item":{"id":"old","kind":"notice","detail":{"computer":{"event":"using"}}}}`)
	if len(s.Quota) != 0 || s.Computer.Active || !s.Computer.Paused {
		t.Fatal("empty quota or historical computer notice restored stale state")
	}
}
