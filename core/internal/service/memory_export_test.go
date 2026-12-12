package service

import "time"

func AfterEraseChunkForTest(s *Threads, f func(int)) { s.afterEraseChunk = f }
func ExpireMemoryPreviewForTest(s *Threads) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.erases {
		p.subject.Deadline = time.Time{}
	}
}
