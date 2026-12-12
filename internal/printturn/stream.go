package printturn

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
)

var ErrProgressLost = errors.New("progress records were lost when the connection reattached")

type progressStream struct {
	out  io.Writer
	wake chan struct{}
	done chan struct{}

	mu       sync.Mutex
	attached bool
	last     uint64
	held     []p.Message
	pending  []p.Message
	bound    bool
	thread   p.ThreadID
	turn     p.TurnID
	ended    chan struct{}
	closed   bool
	lost     bool
	err      error
}

func startProgress(out io.Writer) *progressStream {
	if out == nil {
		return nil
	}
	s := &progressStream{out: out, wake: make(chan struct{}, 1), done: make(chan struct{}), ended: make(chan struct{})}
	go s.write()
	return s
}

func (s *progressStream) add(ev conn.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case ev.Attach != nil:
		if s.attached && ev.Attach.Mode != p.AttachReplay {
			s.lost = true
		}
		s.attached = true
	case ev.Notification != nil:
		var change p.Change
		if json.Unmarshal(ev.Notification.Params, &change) != nil || change.Seq <= s.last {
			return
		}
		s.last = change.Seq
		if !s.bound {
			s.held = append(s.held, *ev.Notification)
			return
		}
		s.queueLocked(*ev.Notification)
	}
	s.signal()
}

func (s *progressStream) bind(thread p.ThreadID, turn p.TurnID) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bound, s.thread, s.turn = true, thread, turn
	for _, m := range s.held {
		s.queueLocked(m)
	}
	s.held = nil
	s.signal()
}

func (s *progressStream) queueLocked(m p.Message) {
	own, terminal := s.ownRecord(m)
	if !own {
		return
	}
	s.pending = append(s.pending, m)
	if terminal {
		select {
		case <-s.ended:
		default:
			close(s.ended)
		}
	}
}

func (s *progressStream) ownRecord(m p.Message) (own, terminal bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(m.Params, &fields) != nil {
		return false, false
	}
	var ref struct {
		ID     string
		Turn   p.TurnID
		Thread p.ThreadID
		State  p.TurnState
	}
	field := func(name string) bool { return json.Unmarshal(fields[name], &ref) == nil }
	switch m.Method {
	case "thread/updated":
		return field("thread") && s.thread != "" && p.ThreadID(ref.ID) == s.thread, false
	case "turn/started", "turn/completed":
		if !field("turn") || p.TurnID(ref.ID) != s.turn {
			return false, false
		}
		return true, ref.State == p.TurnCompleted || ref.State == p.TurnStopped || ref.State == p.TurnFailed
	case "item/delta":
		var id p.TurnID
		return json.Unmarshal(fields["turn"], &id) == nil && id == s.turn, false
	case "item/started", "item/updated", "item/completed":
		return field("item") && ref.Turn == s.turn, false
	case "approval/requested", "approval/resolved":
		return field("approval") && ref.Turn == s.turn, false
	case "question/requested", "question/answered":
		return field("question") && ref.Turn == s.turn, false
	}
	return false, false
}

func (s *progressStream) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *progressStream) write() {
	defer close(s.done)
	for range s.wake {
		s.mu.Lock()
		batch, closed, failed := s.pending, s.closed, s.err != nil
		s.pending = nil
		s.mu.Unlock()
		for _, m := range batch {
			if failed {
				break
			}
			line, err := json.Marshal(m)
			if err == nil {
				_, err = s.out.Write(append(line, '\n'))
			}
			if err != nil {
				s.mu.Lock()
				s.err, failed = err, true
				s.mu.Unlock()
			}
		}
		if closed {
			return
		}
	}
}

func (s *progressStream) finish(ctx context.Context, settled bool) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	wait := settled && s.bound
	s.mu.Unlock()
	if wait {
		timer := time.NewTimer(10 * time.Second)
		select {
		case <-s.ended:
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
	}
	s.mu.Lock()
	s.closed = true
	s.signal()
	s.mu.Unlock()
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if s.lost {
		return ErrProgressLost
	}
	return nil
}
