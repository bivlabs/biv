package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestLargeLoopDetailIsReadableByReference(t *testing.T) {
	v := newView("fixture", nil)
	want := &p.ItemDetail{Evidence: &p.EvidenceDetail{Files: []string{strings.Repeat("x", p.MaxMessageBytes)}}}
	item := v.fitItem(p.Item{Kind: p.ItemEvidence, Detail: want})
	var got p.ItemDetail
	if item.Detail != nil || item.DetailRef == "" || json.Unmarshal([]byte(v.blobs[item.DetailRef].data), &got) != nil ||
		got.Evidence == nil || len(got.Evidence.Files) != 1 || got.Evidence.Files[0] != want.Evidence.Files[0] {
		t.Fatal("oversized evidence did not round-trip through its detail reference")
	}
}

func TestAttachRetentionBoundaries(t *testing.T) {
	at := time.Unix(100, 0)
	fixture := newScreens(t)
	v := newView(fixture.server.incarnation, func() time.Time { return at })
	if err := fixture.server.Register("session/attach", v.attach); err != nil {
		t.Fatal(err)
	}
	for i := range 20003 {
		frame, err := encodeChange("thread/updated", p.ThreadUpdated{Change: p.Change{Seq: uint64(i + 1)}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		v.ring.add(frame, at)
		v.head++
	}
	for _, tc := range []struct {
		start  string
		behind *int
		mode   p.AttachMode
		n      int
	}{
		{v.start, new(20000), p.AttachReplay, 20000},
		{v.start, new(20001), p.AttachSnapshot, 0},
		{v.start, new(0), p.AttachReplay, 0},
		{v.start, new(-1), p.AttachSnapshot, 0},
		{"previous", new(0), p.AttachSnapshot, 0},
		{v.start, nil, p.AttachSnapshot, 0},
	} {
		peer := fixture.dial(t, nil)
		var after *uint64
		if tc.behind != nil {
			after = new(uint64(int(v.head) - *tc.behind))
		}
		r := peer.attach(t, p.AttachParams{After: after, Incarnation: tc.start})
		if r.Mode != tc.mode || r.Seq != v.head {
			t.Fatalf("bad cut: %+v", r)
		}
		if r.Mode == p.AttachReplay && (r.From != *after || r.Snapshot != nil) {
			t.Fatal("bad replay bounds")
		}
		for i := range tc.n {
			if changeSeq(t, peer.recv(t)) != *after+uint64(i)+1 {
				t.Fatalf("replay gap at %d", i)
			}
		}
		v.mu.Lock()
		err := v.publishLocked("thread/updated", p.ThreadUpdated{Change: p.Change{Seq: v.head + 1}}, nil)
		v.mu.Unlock()
		if err != nil || changeSeq(t, peer.recv(t)) != v.head {
			t.Fatal("unexpected notification after replay", err)
		}
		peer.Close()
		<-peer.done
	}
	at = at.Add(30 * time.Minute)
	check := fixture.dial(t, nil)
	idle := check.attach(t, p.AttachParams{After: new(v.head - 1), Incarnation: v.start})
	if idle.Mode != p.AttachSnapshot {
		t.Fatal("idle history did not expire at attach")
	}
	check.Close()
	<-check.done
	f := viewFrame{line: make([]byte, 1<<20)}
	for range 65 {
		v.ring.add(f, at)
		v.head++
	}
	if v.ring.count != 64 || v.ring.bytes != 64<<20 {
		t.Fatal("byte ceiling not applied")
	}
}

func TestQueueMergeBarriersAndByteAccounting(t *testing.T) {
	delta := func(seq uint64, turn, item, text, output string) viewFrame {
		d := &p.ItemDelta{Change: p.Change{Seq: seq}, Turn: p.TurnID(turn), Item: p.ItemID(item), Text: text, Output: output}
		f, err := encodeChange("item/delta", d, d)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	tests := []struct {
		name   string
		middle viewFrame
	}{
		{"item", delta(3, "turn", "B", "b", "")},
		{"turn", delta(3, "other", "A", "b", "")},
		{"channel", delta(3, "turn", "A", "", "b")},
		{"must-send", viewFrame{line: []byte("complete")}},
		{"gap", delta(8, "turn", "A", "b", "")},
		{"merge-limit", delta(3, "turn", "A", strings.Repeat("b", mergeBytes), "")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var q frameQueue
			var window deltaWindow
			for _, f := range []viewFrame{{line: make([]byte, 96<<10)}, delta(2, "turn", "A", "a", ""), tc.middle, delta(4, "turn", "A", "c", "")} {
				if !q.push(window.prepare(f)) {
					t.Fatal("unexpected overflow")
				}
			}
			if count, _ := q.size(); count != 4 {
				t.Fatal("merged across a barrier")
			}
		})
	}
	var q frameQueue
	var window deltaWindow
	if !q.push(window.prepare(viewFrame{line: make([]byte, queueBytes-1)})) || q.push(window.prepare(delta(1, "turn", "A", "x", ""))) {
		t.Fatal("encoded byte overflow accepted")
	}
	q = frameQueue{}
	for _, f := range []viewFrame{{line: make([]byte, 96<<10)}, delta(2, "turn", "A", "\n", ""), delta(3, "turn", "A", "\"", "")} {
		if !q.push(window.prepare(f)) {
			t.Fatal("unexpected overflow")
		}
	}
	q.take()
	f, err := q.take().materialize()
	if count, bytes := q.size(); err != nil || f.delta.SeqFrom != 2 || f.delta.Seq != 3 || f.delta.Text != "\n\"" || bytes != 0 || count != 0 {
		t.Fatal("byte-pressure merge lost text or charged the wrong encoded size")
	}
}

type headerSource struct {
	runs  []core.Run
	reads int
}

func (s *headerSource) List() []core.Run { return s.runs }
func (s *headerSource) SessionLabels(string) ([]core.SessionLabel, error) {
	return []core.SessionLabel{{RootRunID: "0", SessionID: "thread", Label: "label", Revision: 2}}, nil
}
func (s *headerSource) Event(core.RunID, uint64) (core.Run, core.Event, error) {
	s.reads++
	return core.Run{}, core.Event{}, fmt.Errorf("ended journal read")
}
func (s *headerSource) EventBatch(core.RunID, uint64) (core.Run, []core.Event, <-chan struct{}, error) {
	s.reads++
	return core.Run{}, nil, nil, fmt.Errorf("ended journal scanned")
}
func TestTenThousandTurnBootstrapAndAggregateLimit(t *testing.T) {
	source := new(headerSource)
	for i := range 10000 {
		source.runs = append(source.runs, core.Run{ID: core.RunID(fmt.Sprint(i)), SessionID: "thread", SessionIndex: i + 1, State: core.Completed, Sequence: 10, Request: core.Request{Workspace: "/ws"}})
	}
	v := newView("boot", nil)
	c := consumer{v: v, source: source, lang: present.English, cursor: map[core.RunID]uint64{}, active: map[core.RunID]*present.Run{}}
	if err := c.bootstrap(t.Context()); err != nil {
		t.Fatal(err)
	}
	fixture := newScreens(t)
	if err := fixture.server.Register("session/attach", v.attach); err != nil {
		t.Fatal(err)
	}
	peer := fixture.dial(t, nil)
	a := peer.attach(t, p.AttachParams{})
	if a.Seq != 0 || len(a.Snapshot.Threads) != 1 || a.Snapshot.Threads[0].Turns != 10000 || a.Snapshot.Threads[0].Title != "label" || len(a.Snapshot.Running) != 0 || source.reads != 0 {
		t.Fatalf("bad indexed snapshot, %d reads: %+v", source.reads, a)
	}
	peer.Close()
	<-peer.done
	for i := range 1000 {
		r := source.runs[i]
		r.ID += "new"
		r.SessionID = core.SessionID(r.ID)
		r.Request.Workspace = "/" + strings.Repeat("w", 1024)
		v.index.header(r)
	}
	peer = fixture.dial(t, nil)
	peer.send(t, "large", "session/attach", p.AttachParams{})
	m := peer.recv(t)
	fault := m.Error
	peer.Close()
	<-peer.done
	if m.Result != nil || fault == nil || fault.Code != -32001 || fault.Data.Kind != p.ErrTooLarge || fault.Data.Message == "" || len(v.screens) != 0 {
		t.Fatalf("oversize snapshot not refused atomically: %v", fault)
	}
}

func TestSlowSocketReconstructsFastDeltas(t *testing.T) {
	step := make(chan string)
	gate := make(chan struct{})
	f := engineView(t, viewModel{complete: func(ctx context.Context, emit func(string) error) (provider.Turn, error) {
		var b strings.Builder
		for {
			select {
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			case s, ok := <-step:
				if !ok {
					return provider.Turn{Text: b.String()}, nil
				}
				b.WriteString(s)
				if err := emit(s); err != nil {
					return provider.Turn{}, err
				}
			}
		}
	}})
	fast := f.dial(t, nil)
	fast.attach(t, p.AttachParams{})
	slow := f.dial(t, holdNotifications(gate))
	slow.attach(t, p.AttachParams{})
	f.submit(t, "stream", "work")
	var fastText strings.Builder
	var frames []p.Message
	for i := range 50 {
		text := fmt.Sprintf(" %d ", i)
		select {
		case step <- text:
		case <-time.After(5 * time.Second):
			t.Fatal("provider did not ask for next delta")
		}
		for {
			m := fast.recv(t)
			frames = append(frames, m)
			if m.Method == "item/started" {
				var it p.ItemChanged
				if json.Unmarshal(m.Params, &it) != nil {
					t.Fatal("bad item")
				}
				if it.Item.Role == p.RoleBiv {
					fastText.WriteString(it.Item.Text)
					break
				}
			}
			if m.Method == "item/delta" {
				var d p.ItemDelta
				if json.Unmarshal(m.Params, &d) != nil || d.SeqFrom != 0 {
					t.Fatal("fast delta merged")
				}
				fastText.WriteString(d.Text)
				break
			}
		}
	}
	close(step)
	for {
		m := fast.recv(t)
		frames = append(frames, m)
		if m.Method == "turn/completed" {
			break
		}
	}
	close(gate)
	merged := false
	var slowText strings.Builder
	for i := 0; i < len(frames); {
		m := slow.recv(t)
		seq := changeSeq(t, m)
		if m.Method != "item/delta" {
			if m.Method != frames[i].Method || string(m.Params) != string(frames[i].Params) {
				t.Fatal("must-send changed")
			}
			if m.Method == "item/started" {
				var it p.ItemChanged
				json.Unmarshal(m.Params, &it)
				if it.Item.Role == p.RoleBiv {
					slowText.WriteString(it.Item.Text)
				}
			}
			i++
			continue
		}
		var d p.ItemDelta
		if err := json.Unmarshal(m.Params, &d); err != nil {
			t.Fatal(err)
		}
		from := seq
		if d.SeqFrom != 0 {
			from = d.SeqFrom
			merged = true
		}
		if from != uint64(i+1) || seq < from || seq > uint64(len(frames)) {
			t.Fatalf("invalid merge %d..%d", from, seq)
		}
		var constituent strings.Builder
		for ; i < int(seq); i++ {
			var raw p.ItemDelta
			if frames[i].Method != "item/delta" || json.Unmarshal(frames[i].Params, &raw) != nil || raw.Turn != d.Turn || raw.Item != d.Item {
				t.Fatal("invalid delta constituents")
			}
			constituent.WriteString(raw.Text)
		}
		if constituent.String() != d.Text {
			t.Fatal("merged content differs")
		}
		slowText.WriteString(d.Text)
	}
	if !merged || slowText.String() != fastText.String() {
		t.Fatal("slow stream was not losslessly merged")
	}
}
