package protocolbench

import (
	"sync"
	"time"

	"github.com/bivlabs/biv/core/protocol"
)

const (
	window     = 20000
	age        = 30 * time.Minute
	queueSize  = 32
	mergeBytes = 16 << 10
)

var deltaSpec, _ = protocol.Lookup("item/delta")
var completeSpec, _ = protocol.Lookup("item/completed")

type entry struct {
	change
	spec *protocol.Spec
}

type replay struct {
	data  [window]entry
	seq   uint64
	count int
}

func (r *replay) trim(now time.Time) {
	for r.count > 0 {
		i := (r.seq - uint64(r.count)) % window
		if now.Sub(r.data[i].at) <= age {
			break
		}
		r.data[i] = entry{}
		r.count--
	}
}
func (r *replay) append(e entry) entry {
	r.trim(e.at)
	r.seq++
	e.seq = r.seq
	r.data[(r.seq-1)%window] = e
	r.count = min(window, r.count+1)
	return e
}
func (r *replay) after(after uint64, now time.Time) ([]entry, bool) {
	r.trim(now)
	if after > r.seq || after < r.seq-uint64(r.count) {
		return nil, false
	}
	out := make([]entry, 0, r.seq-after)
	for i := after; i < r.seq; i++ {
		out = append(out, r.data[i%window])
	}
	return out, true
}

type slot struct {
	entry
	merged []byte
}
type queue struct {
	mu             sync.Mutex
	cond           *sync.Cond
	slots          [queueSize]slot
	head, n, bytes int
	peak           bounds
	closed         bool
}

func newQueue() *queue { q := new(queue); q.cond = sync.NewCond(&q.mu); return q }

func (q *queue) push(e entry) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	if q.n >= queueSize/2 && e.spec.Droppable {
		tail := &q.slots[(q.head+q.n-1)%queueSize]
		n := len(tail.text) + len(tail.merged) + len(e.text)
		if tail.spec == e.spec && tail.item == e.item && tail.seq+1 == e.seq && n <= mergeBytes {
			if tail.from == 0 {
				tail.from = tail.seq
				tail.merged = append(tail.merged, tail.text...)
				tail.text = ""
			}
			tail.merged = append(tail.merged, e.text...)
			tail.seq = e.seq
			q.bytes += len(e.text)
			q.peak.payload = max(q.peak.payload, q.bytes)
			q.peak.merges++
			return true
		}
	}
	if q.n == queueSize {
		q.closed = true
		q.cond.Broadcast()
		q.peak.cuts++
		return false
	}
	q.slots[(q.head+q.n)%queueSize] = slot{entry: e}
	q.n++
	q.bytes += len(e.text)
	q.peak.entries = max(q.peak.entries, q.n)
	q.peak.payload = max(q.peak.payload, q.bytes)
	q.cond.Signal()
	return true
}
func (q *queue) pop() (entry, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for q.n == 0 && !q.closed {
		q.cond.Wait()
	}
	if q.closed {
		return entry{}, false
	}
	s := q.slots[q.head]
	q.slots[q.head] = slot{}
	q.head = (q.head + 1) % queueSize
	q.n--
	if s.merged != nil {
		s.text = string(s.merged)
	}
	q.bytes -= len(s.text)
	return s.entry, true
}
func (q *queue) stop() { q.mu.Lock(); q.closed = true; q.cond.Broadcast(); q.mu.Unlock() }
