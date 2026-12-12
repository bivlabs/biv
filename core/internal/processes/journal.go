package processes

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

type session struct {
	mu               sync.Mutex
	writeMu          sync.Mutex
	record           Record
	log              *recordlog.Log
	index            processIndex
	changed          chan struct{}
	file             *os.File
	ctx              context.Context
	cancel           context.CancelFunc
	release          func()
	stdin            io.WriteCloser
	terminal         *os.File
	inputs           chan Input
	inputDone        chan struct{}
	inputClosed      bool
	inputPending     int
	privatePrompt    *SecretPrompt
	privateAfter     uint64
	outputBytes      int
	pendingDropped   int64
	fit              bool
	fitCols, fitRows int
}

func openSession(path string) (_ *session, err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	return readSession(file, decodeEvent)
}

func readSession(file *os.File, decode func([]byte, uint64) (Event, error)) (_ *session, err error) {
	p := &session{file: file, changed: make(chan struct{}), index: processIndex{
		inputs: make(map[string]uint64), resizes: make(map[string][]uint64),
		secrets: make(map[string]secretSequences), promptHash: sha256.New(),
	}}
	ready := false
	defer func() {
		if !ready {
			if closeErr := file.Close(); closeErr != nil {
				err = errors.Join(err, closeErr)
			}
		}
	}()
	var rejected *recordlog.Corruption
	p.log, err = recordlog.Open(file, func(sequence uint64, raw []byte) error {
		event, err := decode(raw, sequence)
		if err != nil {
			rejected, _ = err.(*recordlog.Corruption)
			return err
		}
		p.indexEvent(event)
		return nil
	})
	if err != nil {
		if rejected != nil {
			err = rejected
		}
		return nil, err
	}
	ready = true
	return p, nil
}

func (p *session) appendLocked(event Event) error {
	_, err := p.appendEventLocked(event)
	return err
}

func (p *session) appendEventLocked(event Event) (Event, error) {
	event.raw = nil
	event.Sequence, event.Time = p.log.Count()+1, time.Now().UTC()
	event.ProcessID = p.record.ID
	if event.Process != nil {
		copy := event.Process.snapshot()
		copy.Sequence = event.Sequence
		copy.DroppedBytes += p.pendingDropped
		event.Process = &copy
		event.ProcessID = copy.ID
	}
	data, err := json.Marshal(event)
	if err != nil {
		return Event{}, err
	}
	err = p.log.Append(data)
	if err != nil {
		p.record.State, p.record.Error = Failed, "process journal write failed"
		if p.cancel != nil {
			p.cancel()
		}
		close(p.changed)
		p.changed = make(chan struct{})
		return Event{}, fmt.Errorf("persist process event: %w", err)
	}
	p.indexEvent(event)
	if event.Process != nil {
		p.pendingDropped = 0
	}
	close(p.changed)
	p.changed = make(chan struct{})
	event.raw = data
	return event, nil
}

func decodeEvent(raw []byte, sequence uint64) (Event, error) {
	var event Event
	if json.Unmarshal(raw, &event) != nil || event.Sequence != sequence {
		return Event{}, fmt.Errorf("%w: invalid process journal", ErrInvalid)
	}
	return event, nil
}

func (p *session) eventLocked(sequence uint64) (Event, error) {
	raw, err := p.log.Read(sequence)
	if err != nil {
		return Event{}, err
	}
	return decodeEvent(raw, sequence)
}

func (p *session) state() (Record, <-chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.currentRecordLocked(), p.changed
}

func (p *session) currentRecordLocked() Record {
	record := p.record.snapshot()
	record.DroppedBytes += p.pendingDropped
	return record
}

func (p *session) snapshot(after uint64) (View, <-chan struct{}, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	head := p.log.Count()
	if after > head {
		return View{}, nil, ErrInvalid
	}
	var events []Event
	err := p.log.Scan(after, head, func(sequence uint64, raw []byte) error {
		event, err := decodeEvent(raw, sequence)
		if err != nil {
			return err
		}
		events = append(events, event)
		return nil
	})
	if err != nil {
		return View{}, nil, err
	}
	return View{p.currentRecordLocked(), events}, p.changed, nil
}

func (p *session) batch(after uint64) (View, <-chan struct{}, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	head := p.log.Count()
	if after > head {
		return View{}, nil, ErrInvalid
	}
	records, err := p.log.Batch(after, head, 128, 1<<20)
	if err != nil {
		return View{}, nil, err
	}
	var events []Event
	for i, raw := range records {
		event, err := decodeEvent(raw, after+uint64(i)+1)
		if err != nil {
			return View{}, nil, err
		}
		events = append(events, event)
	}
	return View{p.currentRecordLocked(), events}, p.changed, nil
}

type outputWriter struct {
	session *session
	stream  string
}

func (w outputWriter) Write(data []byte) (int, error) {
	p := w.session
	p.mu.Lock()
	defer p.mu.Unlock()
	keep := min(len(data), max(0, (1<<20)-p.outputBytes))
	firstDrop := p.record.DroppedBytes == 0 && keep < len(data)
	if keep != 0 {
		if err := p.appendLocked(Event{Kind: "output", Stream: w.stream, Data: append([]byte(nil), data[:keep]...)}); err != nil {
			return 0, err
		}
	}
	p.pendingDropped += int64(len(data) - keep)
	if firstDrop {
		record := p.record
		if err := p.appendLocked(Event{Kind: "output_truncated", Process: &record}); err != nil {
			return 0, err
		}
	}
	return len(data), nil
}
