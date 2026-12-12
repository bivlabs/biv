package tools

import (
	"bytes"
	"sync"
	"time"
	"unicode/utf8"
)

const outputTail = 4 << 10

type liveOutput struct {
	mu      sync.Mutex
	callID  string
	report  func(string, []byte, int64) error
	every   time.Duration
	tail    []byte
	total   int64
	dirty   bool
	last    time.Time
	timer   *time.Timer
	stopped bool
	err     error
}

func newLiveOutput(callID string, report func(string, []byte, int64) error, every time.Duration) *liveOutput {
	if every == 0 {
		every = 250 * time.Millisecond
	}
	return &liveOutput{callID: callID, report: report, every: every}
}

func (l *liveOutput) Write(data []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped || len(data) == 0 {
		return len(data), nil
	}
	l.total += int64(len(data))
	l.tail = append(l.tail, data...)
	if over := len(l.tail) - outputTail; over > 0 {
		for over < len(l.tail) && !utf8.RuneStart(l.tail[over]) {
			over++
		}
		l.tail = append([]byte(nil), l.tail[over:]...)
	}
	l.dirty = true
	wait := l.every - time.Since(l.last)
	switch {
	case l.every < 0 || wait <= 0:
		l.flushLocked()
	case l.timer == nil:
		l.timer = time.AfterFunc(wait, l.fire)
	}
	return len(data), nil
}

func (l *liveOutput) fire() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.timer = nil
	if !l.stopped && l.dirty {
		l.flushLocked()
	}
}

func (l *liveOutput) flushLocked() {
	l.last, l.dirty = time.Now(), false
	if err := l.report(l.callID, bytes.Clone(l.tail), l.total); err != nil {
		l.stopped, l.err = true, err
	}
}

func (l *liveOutput) stop() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopped = true
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	return l.err
}
