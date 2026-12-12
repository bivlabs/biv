package rpc

import (
	"encoding/json"
	"strings"
	"sync/atomic"

	p "github.com/bivlabs/biv/core/protocol"
)

type delivery struct {
	viewFrame
	suffix           string
	from             uint64
	raw, escaped, sz int
}

func digits(n uint64) int {
	i := 1
	for n >= 10 {
		n /= 10
		i++
	}
	return i
}

type deltaWindow struct {
	text     strings.Builder
	last     *p.ItemDelta
	overhead int
}

func consecutive(a, b *p.ItemDelta) bool {
	return a != nil && b != nil && a.Turn == b.Turn && a.Item == b.Item &&
		a.Seq+1 == b.Seq && (a.Output == "") == (b.Output == "")
}

func (w *deltaWindow) prepare(f viewFrame) *delivery {
	out := &delivery{viewFrame: f, sz: len(f.line)}
	d := f.delta
	if d == nil {
		*w = deltaWindow{}
		return out
	}
	text := d.Text
	if d.Output != "" {
		text = d.Output
	}
	out.raw = len(text)
	if out.raw > mergeBytes {
		*w = deltaWindow{}
		return out
	}
	if !consecutive(w.last, d) {
		w.text.Reset()
		quoted, _ := json.Marshal(text)
		w.overhead = len(f.line) - digits(d.Seq) - (len(quoted) - 2)
	}
	if w.text.Len()+len(text) > 2*mergeBytes {
		prev := w.text.String()
		w.text.Reset()
		w.text.Grow(2 * mergeBytes)
		w.text.WriteString(prev[len(prev)-mergeBytes:])
	}
	w.text.WriteString(text)
	w.last = d
	out.suffix = w.text.String()
	out.escaped = len(f.line) - digits(d.Seq) - w.overhead
	return out
}

func (f *delivery) materialize() (viewFrame, error) {
	if f.from == 0 {
		return f.viewFrame, nil
	}
	d := *f.delta
	d.SeqFrom = f.from
	text := f.suffix[len(f.suffix)-f.raw:]
	if d.Output != "" {
		d.Output = text
	} else {
		d.Text = text
	}
	return encodeChange("item/delta", d, &d)
}

type frameQueue struct {
	frames  [32]atomic.Pointer[delivery]
	head    uint32
	tail    uint32
	usage   atomic.Int64
	mergeAt int
}

const oneFrame = 1 << 32

func (q *frameQueue) size() (int, int) {
	u := q.usage.Load()
	return int(u >> 32), int(uint32(u))
}

func (q *frameQueue) push(f *delivery) bool {
	count, bytes := q.size()
	at := q.mergeAt
	if at == 0 {
		at = len(q.frames) / 2
	}
	if f.delta != nil && count > 0 && (count >= at || bytes >= 96<<10) {
		slot := &q.frames[(q.tail-1)%uint32(len(q.frames))]
		old := slot.Load()
		if old != nil && consecutive(old.delta, f.delta) && old.raw+f.raw <= mergeBytes {
			m := *f
			m.from = old.from
			if m.from == 0 {
				m.from = old.delta.Seq
			}
			m.raw += old.raw
			m.escaped += old.escaped
			m.sz += old.escaped + len(`,"seq_from":`) + digits(m.from)
			extra := int64(m.sz - old.sz)
			if bytes+int(extra) <= queueBytes {
				q.usage.Add(extra)
				if slot.CompareAndSwap(old, &m) {
					return true
				}
				q.usage.Add(-extra)
			}
		}
		count, bytes = q.size()
	}
	if count == len(q.frames) || bytes+f.sz > queueBytes {
		return false
	}
	q.usage.Add(oneFrame + int64(f.sz))
	q.frames[q.tail%uint32(len(q.frames))].Store(f)
	q.tail++
	return true
}

func (q *frameQueue) take() *delivery {
	f := q.frames[q.head%uint32(len(q.frames))].Swap(nil)
	if f != nil {
		q.head++
		q.usage.Add(-oneFrame - int64(f.sz))
	}
	return f
}
