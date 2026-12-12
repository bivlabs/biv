package rpc

import "maps"

func NextScreenQueue(v *View) func(int) int {
	v.mu.Lock()
	existing := maps.Clone(v.screens)
	v.mu.Unlock()
	return func(n int) int {
		v.mu.Lock()
		defer v.mu.Unlock()
		count := 0
		for s := range v.screens {
			if _, found := existing[s]; !found {
				s.live.mergeAt = n
				count++
			}
		}
		return count
	}
}

func ObserveBacklog(v *View) (entries, bytes, retained, replayBytes int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for s := range v.screens {
		n, b := s.live.size()
		entries = max(entries, n)
		bytes = max(bytes, b)
	}
	return entries, bytes, v.ring.count, v.ring.bytes
}
