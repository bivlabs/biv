package rpc

import (
	"encoding/json"
	"net"
	"strconv"
	"strings"
	"testing"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestBlockedWriterCannotHoldUpAnotherOutbox(t *testing.T) {
	fixture, v := streamFixture(t)
	blocked, release := make(chan struct{}), make(chan struct{})
	slow := fixture.dial(t, func(m p.Message, closed <-chan struct{}) error {
		if m.Method == "thread/updated" {
			close(blocked)
			select {
			case <-release:
			case <-closed:
				return net.ErrClosed
			}
		}
		return nil
	})
	slow.attach(t, p.AttachParams{})
	v.mu.Lock()
	var stalled *subscription
	for s := range v.screens {
		stalled = s
		stalled.live.mergeAt = 1
	}
	err := v.publishLocked("thread/updated", p.ThreadUpdated{Change: p.Change{Seq: 1}}, nil)
	v.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	waitWriter(t, blocked)
	fast := fixture.dial(t, nil)
	fast.attach(t, p.AttachParams{})

	want := strings.Repeat("a<&\t한", 20)
	func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		for seq := uint64(2); seq <= 21; seq++ {
			d := p.ItemDelta{Change: p.Change{Seq: seq}, Turn: "t", Item: "i", Text: "a<&\t한"}
			if err := v.publishLocked("item/delta", d, &d); err != nil {
				t.Fatal(err)
			}
			m := fast.recv(t)
			var got p.ItemDelta
			if json.Unmarshal(m.Params, &got) != nil || got != d {
				t.Fatalf("fast deltas must stay independent: %+v", m)
			}
		}
		tail := stalled.live.frames[(stalled.live.tail-1)%uint32(len(stalled.live.frames))].Load()
		if tail == nil || tail.from != 2 || tail.delta.Seq != 21 || tail.raw != len(want) || tail.delta.Text == want {
			t.Fatal("blocked outbox did not borrow the unencoded range")
		}
		d := *tail.delta
		d.SeqFrom, d.Text = 2, want
		wire, err := encodeChange("item/delta", d, &d)
		if n, size := stalled.live.size(); err != nil || n != 1 || size != len(wire.line) {
			t.Fatalf("logical charge %d/%d, want 1/%d (%v)", n, size, len(wire.line), err)
		}
	}()
	close(release)
	slow.recv(t)
	m := slow.recv(t)
	var got p.ItemDelta
	if json.Unmarshal(m.Params, &got) != nil || got.SeqFrom != 2 || got.Seq != 21 || got.Text != want {
		t.Fatal("slow writer did not render its full merged range", m)
	}
}

func TestDeferredMergeSurvivesWindowRotation(t *testing.T) {
	var window deltaWindow
	q := frameQueue{mergeAt: 1}
	parts := make([]string, 1300)
	for i := range parts {
		parts[i] = strings.Repeat("x", 45) + strconv.Itoa(i) + "<\u2028\t\""
		d := p.ItemDelta{Change: p.Change{Seq: uint64(i + 1)}, Turn: `<turn>`, Item: `"item"`, Output: parts[i]}
		f, err := encodeChange("item/delta", d, &d)
		if err != nil || !q.push(window.prepare(f)) {
			t.Fatalf("push %d: %v", i+1, err)
		}
	}
	count, bytes := q.size()
	if count < 4 {
		t.Fatal("did not span multiple merge windows")
	}
	next, wireBytes := uint64(1), 0
	for part := q.take(); part != nil; part = q.take() {
		f, err := part.materialize()
		if err != nil || len(f.line) != part.sz {
			t.Fatalf("charge %d, encoded %d: %v", part.sz, len(f.line), err)
		}
		d := f.delta
		if d.SeqFrom != next || d.Seq > uint64(len(parts)) || d.Seq < next ||
			len(d.Output) > mergeBytes || d.Output != strings.Join(parts[next-1:d.Seq], "") {
			t.Fatalf("corrupt merged range %d..%d (expected from %d)", d.SeqFrom, d.Seq, next)
		}
		wireBytes += len(f.line)
		next = d.Seq + 1
	}
	if next != uint64(len(parts))+1 || wireBytes != bytes {
		t.Fatalf("drained through %d, %d bytes; want %d, %d", next-1, wireBytes, len(parts), bytes)
	}
}
