package rpc

import (
	"encoding/json"
	"time"
	"unicode/utf8"

	p "github.com/bivlabs/biv/core/protocol"
)

const (
	queueBytes = 256 << 10
	mergeBytes = 16 << 10
)

type viewFrame struct {
	line  []byte
	delta *p.ItemDelta
}

func encodeChange(method string, payload any, d *p.ItemDelta) (viewFrame, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return viewFrame{}, err
	}
	line, err := p.Encode(p.Message{Method: method, Params: raw})
	return viewFrame{line, d}, err
}

func (v *View) publishDelta(delta p.ItemDelta) error {
	output := delta.Output != ""
	text := delta.Text
	if output {
		text = delta.Output
	}
	for len(text) > 0 {
		n := min(len(text), 32<<10)
		for n < len(text) && !utf8.RuneStart(text[n]) && n > 0 {
			n--
		}
		if n == 0 {
			n = 1
		}
		d := delta
		d.Seq = v.head + 1
		if output {
			d.Output = text[:n]
		} else {
			d.Text = text[:n]
		}
		if err := v.publishLocked("item/delta", d, &d); err != nil {
			return err
		}
		text = text[n:]
	}
	return nil
}

type retained struct {
	frame viewFrame
	at    time.Time
}
type historyRing struct {
	entries             []retained
	first, count, bytes int
}

func (r *historyRing) trim(now time.Time, extra int) {
	for r.count > 0 && (r.count >= 20000 && extra > 0 || r.bytes+extra > 64<<20 || !r.entries[r.first].at.Add(30*time.Minute).After(now)) {
		r.bytes -= len(r.entries[r.first].frame.line)
		r.entries[r.first] = retained{}
		r.first = (r.first + 1) % len(r.entries)
		r.count--
	}
}
func (r *historyRing) add(f viewFrame, at time.Time) {
	r.trim(at, len(f.line))
	if r.count == len(r.entries) {
		buf := make([]retained, min(20000, max(32, 2*r.count)))
		for i := range r.count {
			buf[i] = r.entries[(r.first+i)%len(r.entries)]
		}
		r.entries = buf
		r.first = 0
	}
	r.entries[(r.first+r.count)%len(r.entries)] = retained{f, at}
	r.count++
	r.bytes += len(f.line)
}
func (r *historyRing) after(after, head uint64) ([]viewFrame, bool) {
	if after > head || head-after > uint64(r.count) {
		return nil, false
	}
	frames := make([]viewFrame, 0, head-after)
	for i := r.count - int(head-after); i < r.count; i++ {
		frames = append(frames, r.entries[(r.first+i)%len(r.entries)].frame)
	}
	return frames, true
}
