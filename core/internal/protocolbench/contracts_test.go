package protocolbench

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

func TestExpiredCursorRestoresRunningTextAndFollowsLive(t *testing.T) {
	r := newRPC(t, 0)
	r.publish(time.Now().Add(-age-time.Minute), "before", false)
	var old uint64
	s := opened(t, r, &old)
	if s.seq != 1 || s.snapshot == nil || len(s.snapshot.Running) != 1 || s.snapshot.Running[0].Items[0].Text != "before" {
		t.Fatalf("incomplete fallback at %d: %+v", s.seq, s.snapshot)
	}
	r.publish(time.Now(), "after", false)
	e, err := s.next()
	if err != nil || e.seq != 2 || e.text != "after" {
		t.Fatalf("after snapshot: %+v %v", e, err)
	}
}

func TestReplayBoundaryAfterWrap(t *testing.T) {
	var r replay
	now := time.Now()
	for range window + 3 {
		r.append(entry{change: change{at: now}})
	}
	if _, ok := r.after(2, now); ok {
		t.Fatal("obsolete cursor accepted")
	}
	all, ok := r.after(3, now)
	if !ok || len(all) != window {
		t.Fatalf("boundary: %d %v", len(all), ok)
	}
	for i, e := range all {
		if e.seq != uint64(i+4) {
			t.Fatalf("entry %d has seq %d", i, e.seq)
		}
	}
}

func TestMustSendOverflowDisconnectsAndReplays(t *testing.T) {
	r := newRPC(t, 0)
	s := opened(t, r, nil)
	r.publish(time.Now(), "first", true)
	first, err := s.next()
	if err != nil || first.text != "first" {
		t.Fatalf("first: %+v %v", first, err)
	}
	payload := strings.Repeat("x", 8192)
	const count = 100
	for range count {
		r.publish(time.Now(), payload, true)
	}
	for i := 0; ; i++ {
		_, err := s.next()
		if err != nil {
			break
		}
		if i >= count-1 {
			t.Fatal("stalled connection retained an overflowing must-send backlog")
		}
	}
	s = opened(t, r, &first.seq)
	if s.snapshot != nil {
		t.Fatal("retained must-send changes fell back to snapshot")
	}
	for i := range count {
		e, err := s.next()
		if err != nil || e.seq != uint64(i+2) || e.text != payload {
			t.Fatalf("replay seq %d: %v", e.seq, err)
		}
	}
}
func TestMergedRangeCannotSpanAnotherItem(t *testing.T) {
	q := newQueue()
	for i := 1; i <= 32; i++ {
		id := p.ItemID("A")
		if i == 22 {
			id = "B"
		}
		if !q.push(entry{spec: &deltaSpec, change: change{seq: uint64(i), text: token(uint64(i)), item: id}}) {
			t.Fatal("unexpected disconnect")
		}
	}
	for after := uint64(0); after < 32; {
		e, ok := q.pop()
		if !ok {
			t.Fatal("missing entry")
		}
		from := e.from
		if from == 0 {
			from = e.seq
		}
		if from != after+1 || from <= 22 && e.seq >= 22 && (e.item != "B" || from != 22 || e.seq != 22) {
			t.Fatalf("invalid %s coverage %d..%d after %d", e.item, from, e.seq, after)
		}
		after = e.seq
	}
}

func BenchmarkParamsCodec(b *testing.B) {
	if !hasV2 {
		b.Skip("JSON v2 requires Go 1.27")
	}
	if os.Getenv("BIV_PROTOCOL_BENCH") != "1" {
		b.Skip("full measurement only")
	}
	d := timedDelta{p.ItemDelta{Change: p.Change{Seq: 123}, Turn: runID, Item: itemID, Text: "word"}, time.Now().UnixNano()}
	for _, codec := range []string{"v1", "v2"} {
		b.Run(codec, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var raw []byte
				var got timedDelta
				var err error
				if codec == "v1" {
					raw, err = json.Marshal(d)
					if err == nil {
						err = json.Unmarshal(raw, &got)
					}
				} else {
					raw, err = marshalParams(d)
					if err == nil {
						err = unmarshalParams(raw, &got)
					}
				}
				if err != nil || got != d {
					b.Fatal("round trip:", err)
				}
			}
		})
	}
}
