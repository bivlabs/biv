package service

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"time"

	"github.com/bivlabs/biv/core/internal/agent/runtools"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/removal"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

const LeaveGrace = time.Minute

func (s *ThreadRemoval) markOnLeave(ctx context.Context, run core.Run, on bool) (runtools.RemoveConversationResult, error) {
	out := runtools.RemoveConversationResult{Action: runtools.KeepOnLeave}
	if on {
		out.Action = runtools.RemoveOnLeave
	}
	if s.Marks == nil || s.Threads == nil {
		return out, errRemovalNotReady
	}
	if core.ThreadAttendance(run.SessionID) != p.Attended {
		out.Refused = runtools.RemoveNotAttended
		return out, nil
	}
	thread := p.ThreadID(run.SessionID)
	s.mu.Lock()
	defer s.mu.Unlock()
	mark, marked := s.Marks.Marked(string(thread))
	if marked != on {
		var err error
		if on {
			err = s.markLocked(ctx, run)
		} else {
			err = s.unmarkLocked(ctx, mark)
		}
		if err != nil {
			return out, err
		}
		if on {
			leaveHoldReaders(s.Threads, thread)
		}
		if s.PublishLeave != nil {
			if err := s.PublishLeave(thread, on); err != nil {
				return out, err
			}
		}
	}
	out.Done, out.Said = true, present.ConversationLeaveSaid(present.LiveLanguage(run, s.Threads.Lang), on)
	return out, nil
}

var leaveMemoryAccess = core.MemoryControlAccess{User: true, Workspace: true}

func (s *ThreadRemoval) markLocked(ctx context.Context, run core.Run) error {
	key := memory.ControlKey{Workspace: run.Request.Workspace, SessionID: string(run.SessionID)}
	mark := removal.Mark{Version: 1, Thread: key.SessionID, Workspace: key.Workspace, State: removal.LeaveMarked, At: s.Now().UTC()}
	e := s.Threads.Engine
	state, err := e.MemoryControl(ctx, key)
	if err != nil {
		return err
	}
	if state.Mode != memory.MemoryOn {
		return s.Marks.Append(mark)
	}
	mark.PriorMode = string(state.Mode)
	if err := s.Marks.Append(mark); err != nil {
		return err
	}
	receipt, err := e.ChangeMemoryControl(ctx, memory.ControlChange{ControlKey: key, RequestID: "leave-" + rand.Text(),
		ExpectedRevision: state.Revision, Mode: memory.RecallOnly}, leaveMemoryAccess)
	if err != nil {
		mark.State, mark.At = removal.LeaveKept, s.Now().UTC()
		return errors.Join(err, s.Marks.Append(mark))
	}
	mark.Revision = receipt.Revision
	if err := s.Marks.Append(mark); err != nil {
		_, back := e.ChangeMemoryControl(ctx, memory.ControlChange{ControlKey: key, RequestID: "leave-back-" + rand.Text(),
			ExpectedRevision: receipt.Revision, Mode: state.Mode}, leaveMemoryAccess)
		return errors.Join(err, back)
	}
	return nil
}

func leaveMemoryBack(ctx context.Context, e *core.Engine, mark removal.Mark) error {
	if mark.Revision == 0 {
		return nil
	}
	key := memory.ControlKey{Workspace: mark.Workspace, SessionID: mark.Thread}
	state, err := e.MemoryControl(ctx, key)
	if err != nil || state.Revision != mark.Revision || state.Mode != memory.RecallOnly {
		return err
	}
	_, err = e.ChangeMemoryControl(ctx, memory.ControlChange{ControlKey: key, RequestID: "keep-" + rand.Text(),
		ExpectedRevision: state.Revision, Mode: memory.ControlMode(mark.PriorMode)}, leaveMemoryAccess)
	return err
}

func leaveRestored(ctx context.Context, s *ThreadRemoval, record removal.Record) error {
	if s.Marks == nil {
		return nil
	}
	if mark, _ := s.Marks.Marked(record.Thread); mark.Thread == record.Thread && mark.State == removal.LeaveDone {
		return leaveMemoryBack(ctx, s.Threads.Engine, mark)
	}
	return nil
}

func (s *ThreadRemoval) unmarkLocked(ctx context.Context, mark removal.Mark) error {
	if err := leaveMemoryBack(ctx, s.Threads.Engine, mark); err != nil {
		return err
	}
	thread := p.ThreadID(mark.Thread)
	delete(s.due, thread)
	s.unwait(thread)
	mark.State, mark.At = removal.LeaveKept, s.Now().UTC()
	return s.Marks.Append(mark)
}

func (s *ThreadRemoval) Leave(ctx context.Context, who control.Principal, q p.ThreadLeaveParams) (p.ThreadLeaveResult, error) {
	if err := require(who, "submit"); err != nil {
		return p.ThreadLeaveResult{}, err
	}
	if s.Marks == nil || s.Threads == nil {
		return p.ThreadLeaveResult{}, errRemovalNotReady
	}
	mark, marked := s.Marks.Marked(string(q.Thread))
	if !marked {
		return p.ThreadLeaveResult{}, nil
	}
	if !access.Workspace(who, mark.Workspace) {
		return p.ThreadLeaveResult{}, control.ErrForbidden
	}
	leaveRelease(ctx, s.Threads, q.Thread)
	s.mu.Lock()
	defer s.mu.Unlock()
	removed, err := s.leaveLocked(ctx, q.Thread, s.Now().UTC())
	return p.ThreadLeaveResult{Removed: removed}, err
}

func (s *ThreadRemoval) leaveLocked(ctx context.Context, thread p.ThreadID, now time.Time) (bool, error) {
	mark, marked := s.Marks.Marked(string(thread))
	if !marked || s.Threads.boundElsewhere(thread, "") {
		return false, nil
	}
	s.wait(thread)
	live, err := s.liveTargets(mark.Workspace)
	out := runtools.RemoveConversationResult{Action: runtools.RemoveRemove}
	gone := false
	if err == nil {
		if i := slices.IndexFunc(live, func(t removalTarget) bool { return t.candidate.ID == string(thread) }); i < 0 {
			gone = true
		} else if out.Refused = s.readRefusal(live[i]); out.Refused == "" {
			out, err = s.removeLive(ctx, out, live[i], now, false)
		}
	}
	if s.leaveTried != nil {
		s.leaveTried(thread)
	}
	if out.Done || gone {
		err = errors.Join(err, s.closeMarkLocked(mark, now))
	} else if err == nil && out.Refused == runtools.RemoveRunning {
		return false, nil
	}
	s.unwait(thread)
	if _, still := s.Marks.Marked(string(thread)); still {
		s.dueLocked(thread, now.Add(LeaveGrace))
		err = errors.Join(err, s.armLocked())
	}
	return out.Done, err
}

func (s *ThreadRemoval) closeMarkLocked(mark removal.Mark, now time.Time) error {
	delete(s.due, p.ThreadID(mark.Thread))
	s.unwait(p.ThreadID(mark.Thread))
	mark.State, mark.At = removal.LeaveDone, now
	return s.Marks.Append(mark)
}

func (s *ThreadRemoval) leaveDueLocked(ctx context.Context, now time.Time) error {
	var err error
	for thread, at := range s.due {
		if now.Before(at) {
			continue
		}
		delete(s.due, thread)
		_, leaveErr := s.leaveLocked(ctx, thread, now)
		err = errors.Join(err, leaveErr)
	}
	return err
}

func (s *ThreadRemoval) dueLocked(thread p.ThreadID, at time.Time) {
	if s.due == nil {
		s.due = map[p.ThreadID]time.Time{}
	}
	s.due[thread] = at
}

func (s *ThreadRemoval) wait(thread p.ThreadID) {
	s.leaveMu.Lock()
	defer s.leaveMu.Unlock()
	if s.waiting == nil {
		s.waiting = map[p.ThreadID]bool{}
	}
	s.waiting[thread] = true
}

func (s *ThreadRemoval) unwait(thread p.ThreadID) bool {
	s.leaveMu.Lock()
	defer s.leaveMu.Unlock()
	was := s.waiting[thread]
	delete(s.waiting, thread)
	return was
}

func (s *ThreadRemoval) Settled(thread p.ThreadID) {
	if !s.unwait(thread) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dueLocked(thread, s.Now().UTC())
	_ = s.armLocked()
}

func (s *ThreadRemoval) left(thread p.ThreadID) {
	if s.Marks == nil {
		return
	}
	if _, marked := s.Marks.Marked(string(thread)); !marked {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dueLocked(thread, s.Now().UTC().Add(LeaveGrace))
	_ = s.armLocked()
}

func (s *ThreadRemoval) held(thread p.ThreadID) {
	s.unwait(thread)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.due[thread]; ok {
		delete(s.due, thread)
		_ = s.armLocked()
	}
}

func (s *ThreadRemoval) Leaving() []p.ThreadID {
	if s.Marks == nil {
		return nil
	}
	var out []p.ThreadID
	for _, mark := range s.Marks.Holding() {
		out = append(out, p.ThreadID(mark.Thread))
	}
	return out
}

func leaveHold(ctx context.Context, who control.Principal, s *Threads, thread p.ThreadID) bool {
	r := s.Leaving
	if r == nil || r.Marks == nil {
		return false
	}
	c := connectionFor(ctx, who)
	s.mu.Lock()
	if c != nil {
		leaveReadLocked(s, c, thread)
	}
	_, marked := r.Marks.Marked(string(thread))
	if marked && c != nil {
		s.holdBoundLocked(c, thread)
	}
	s.mu.Unlock()
	if marked && c != nil {
		r.held(thread)
	}
	return marked
}

func leaveReadLocked(s *Threads, c *attendanceConnection, thread p.ThreadID) {
	if s.leaveReaders[thread][c] {
		return
	}
	if s.leaveReaders == nil {
		s.leaveReaders = map[p.ThreadID]map[*attendanceConnection]bool{}
	}
	if s.leaveReaders[thread] == nil {
		s.leaveReaders[thread] = map[*attendanceConnection]bool{}
	}
	s.leaveReaders[thread][c] = true
	context.AfterFunc(c.life, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.leaveReaders[thread], c)
		if len(s.leaveReaders[thread]) == 0 {
			delete(s.leaveReaders, thread)
		}
	})
}

func leaveHoldReaders(s *Threads, thread p.ThreadID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.leaveReaders[thread] {
		if c.life.Err() == nil {
			s.holdBoundLocked(c, thread)
		}
	}
}

func leaveInherited(s *Threads, thread p.ThreadID) bool {
	if s.Leaving == nil || s.Leaving.Marks == nil {
		return false
	}
	_, marked := s.Leaving.Marks.Marked(string(thread))
	return marked
}

func leaveRelease(ctx context.Context, s *Threads, thread p.ThreadID) {
	c, _ := ctx.Value(attendanceKey{}).(*attendanceConnection)
	if c == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if held := s.bound[thread]; held != nil {
		delete(held, c)
		if len(held) == 0 {
			delete(s.bound, thread)
		}
	}
}

func leaveMarkReserved(s *Threads, t p.Thread, attendance p.Attendance) error {
	if s.Leaving == nil || s.Leaving.Marks == nil || attendance == "" {
		return core.ErrInvalid
	}
	return s.Leaving.Marks.Append(removal.Mark{Version: 1, Thread: string(t.ID), Workspace: t.Workspace, State: removal.LeaveMarked, At: t.CreatedAt})
}
