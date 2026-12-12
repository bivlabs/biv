package service

import (
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

func LeaveSetTimer(s *ThreadRemoval, after func(time.Duration, func()) func() bool) { s.after = after }

func LeaveOnTry(s *ThreadRemoval, tried func(p.ThreadID)) { s.leaveTried = tried }

func LeaveWaiting(s *ThreadRemoval, thread p.ThreadID) bool {
	s.leaveMu.Lock()
	defer s.leaveMu.Unlock()
	return s.waiting[thread]
}
