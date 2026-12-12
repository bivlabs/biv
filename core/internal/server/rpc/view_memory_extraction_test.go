package rpc

import (
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	p "github.com/bivlabs/biv/core/protocol"
)

type memoryExtractionSource []core.Run

func (s memoryExtractionSource) run(id core.RunID) core.Run {
	for _, r := range s {
		if r.ID == id {
			return r
		}
	}
	return core.Run{}
}
func (s memoryExtractionSource) List() []core.Run { return s }
func (memoryExtractionSource) SessionLabels(string) ([]core.SessionLabel, error) {
	return nil, nil
}
func (s memoryExtractionSource) Event(id core.RunID, sequence uint64) (core.Run, core.Event, error) {
	r := s.run(id)
	return r, core.Event{RunID: id, Sequence: sequence, Kind: "state", Time: r.CreatedAt, Run: &r}, nil
}
func (s memoryExtractionSource) EventBatch(id core.RunID, after uint64) (core.Run, []core.Event, <-chan struct{}, error) {
	r := s.run(id)
	return r, []core.Event{{RunID: id, Sequence: after + 1, Kind: "state", Time: r.CreatedAt, Run: &r}}, nil, nil
}

func TestViewLeavesMemoryExtractionRunsOut(t *testing.T) {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	talk := core.Run{ID: "talk", SessionID: "talk", SessionIndex: 1, State: core.Completed, Sequence: 2, CreatedAt: at, UpdatedAt: at,
		Request: core.Request{Workspace: "/ws"}}
	extract := core.Run{ID: "extract", SessionID: "extract", SessionIndex: 1, State: core.Running, Sequence: 1, CreatedAt: at, UpdatedAt: at,
		Request: core.Request{Workspace: "/ws", Mode: "plan", MaxTurns: 1, MemoryExtraction: &core.MemoryExtraction{SessionID: "talk"}}}
	v := newView("extract", nil)
	c := consumer{v: v, source: memoryExtractionSource{talk, extract}, lang: present.English,
		itemKind: func(string) p.ItemKind { return "" }, cursor: map[core.RunID]uint64{}, active: map[core.RunID]*present.Run{}}
	if err := c.bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, shown := v.index.threads["extract"]; shown || v.index.threads["talk"] == nil || len(v.index.running) != 0 {
		t.Fatalf("startup threads %v, running %d", v.index.threads, len(v.index.running))
	}
	if err := c.consume(t.Context(), map[core.RunID]core.CommitMark{"extract": {Through: 3}}, true); err != nil {
		t.Fatal(err)
	}
	if _, shown := v.index.threads["extract"]; shown || v.head != 0 || len(v.index.running) != 0 || c.cursor["extract"] != 3 {
		t.Fatalf("live threads %v, head %d, running %d, cursor %d", v.index.threads, v.head, len(v.index.running), c.cursor["extract"])
	}
}
