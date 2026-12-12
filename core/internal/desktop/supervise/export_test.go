package supervise

import "time"

func SetWait(s *Supervisor, d time.Duration) { s.wait = d }

func Waits(s *Supervisor) <-chan struct{} {
	ch := make(chan struct{}, 16)
	s.waiting = func() { ch <- struct{}{} }
	return ch
}
