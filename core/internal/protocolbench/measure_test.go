package protocolbench

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

type metrics map[string]float64
type result struct {
	lat               []int64
	dup, lost, merged int
	err               error
}

var words = [4]string{"this", " is ", "some", "text"}

func token(seq uint64) string { return words[(seq-1)%uint64(len(words))] }
func receive(s *screen, after, end uint64) result {
	r := result{lat: make([]int64, 0, end-after)}
	for after < end {
		e, err := s.next()
		if err != nil {
			r.err = err
			return r
		}
		from := e.from
		if from == 0 {
			from = e.seq
		}
		if from > e.seq || e.seq > end || e.item != itemID || from == 0 {
			r.err = fmt.Errorf("invalid coverage %d..%d", from, e.seq)
			return r
		}
		n := int(e.seq - from + 1)
		if len(e.text) != 4*n {
			r.err = fmt.Errorf("range %d..%d has %d bytes", from, e.seq, len(e.text))
			return r
		}
		for i := range n {
			if e.text[i*4:i*4+4] != token(from+uint64(i)) {
				r.err = fmt.Errorf("wrong token at %d", from+uint64(i))
				return r
			}
		}
		delay := time.Since(e.at).Nanoseconds()
		if from > after+1 {
			r.lost += int(from - after - 1)
		}
		if from <= after {
			r.dup += int(min(after, e.seq) - from + 1)
		}
		r.merged += n - 1
		for range n {
			r.lat = append(r.lat, delay)
		}
		after = max(after, e.seq)
	}
	return r
}
func check(t testing.TB, r result) {
	t.Helper()
	if r.err != nil || r.dup != 0 || r.lost != 0 {
		t.Fatalf("delivery: duplicates=%d lost=%d err=%v", r.dup, r.lost, r.err)
	}
}
func pct(values []int64, q float64) float64 {
	slices.Sort(values)
	return float64(values[int(math.Ceil(float64(len(values))*q))-1]) / 1e6
}
func opened(t testing.TB, side transport, after *uint64) *screen {
	t.Helper()
	s, err := side.open(after)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	return s
}

func produce(side transport, n int, paced bool) {
	send := func(i int) { side.publish(time.Now(), token(uint64(i)), false) }
	if !paced {
		for i := 1; i <= n; i++ {
			send(i)
		}
		return
	}
	start := time.Now()
	ticker := time.NewTicker(500 * time.Microsecond)
	defer ticker.Stop()
	for sent := 0; sent < n; {
		now := <-ticker.C
		due := min(n, int(now.Sub(start)/(500*time.Microsecond)))
		for sent < due {
			sent++
			send(sent)
		}
	}
}

func cpuTime() time.Duration {
	var u syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
		panic(err)
	}
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}
func fast(t testing.TB, side transport, n int, paced bool) metrics {
	s := opened(t, side, nil)
	done := make(chan result, 1)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	cpu := cpuTime()
	start := time.Now()
	go func() { done <- receive(s, 0, uint64(n)) }()
	produce(side, n, paced)
	r := <-done
	elapsed := time.Since(start)
	used := cpuTime() - cpu
	runtime.ReadMemStats(&after)
	check(t, r)
	return metrics{"p50-ms": pct(r.lat, .5), "p99-ms": pct(r.lat, .99), "allocs/delta": float64(after.Mallocs-before.Mallocs) / float64(n), "B/delta": float64(after.TotalAlloc-before.TotalAlloc) / float64(n), "cpu-s": used.Seconds(), "deltas/s": float64(n) / elapsed.Seconds(), "merged": float64(r.merged), "deltas": float64(n)}
}

func history(t testing.TB, side transport, n int) metrics {
	start := time.Now()
	got, size, err := side.history()
	elapsed := time.Since(start)
	if err != nil || got != n {
		t.Fatalf("history: %d turns, want %d: %v", got, n, err)
	}
	return metrics{"first-screen-ms": float64(elapsed) / 1e6, "snapshot-B": float64(size), "turns": float64(got)}
}

func resume(t testing.TB, side transport, n int) metrics {
	s := opened(t, side, nil)
	side.publish(time.Now(), token(1), false)
	first, err := s.next()
	if err != nil || first.seq != 1 {
		t.Fatalf("first cursor %d: %v", first.seq, err)
	}
	s.close()
	for i := 2; i <= n+1; i++ {
		side.publish(time.Now(), token(uint64(i)), false)
	}
	start := time.Now()
	s = opened(t, side, &first.seq)
	if s.snapshot != nil {
		t.Fatal("unexpected snapshot for retained cursor")
	}
	r := receive(s, first.seq, uint64(n+1))
	elapsed := time.Since(start)
	check(t, r)
	return metrics{"catch-up-ms": float64(elapsed) / 1e6, "losses": float64(r.lost), "duplicates": float64(r.dup), "changes": float64(n)}
}
func three(t testing.TB, side transport, n int, paced, stalled bool) metrics {
	var streams [3]*screen
	var done [3]chan result
	for i := range streams {
		streams[i] = opened(t, side, nil)
		done[i] = make(chan result, 1)
	}
	runtime.GC()
	var base, end runtime.MemStats
	runtime.ReadMemStats(&base)
	read := func(i int) { done[i] <- receive(streams[i], 0, uint64(n)) }
	for i := range streams {
		if i != 2 || !stalled {
			go read(i)
		}
	}
	produce(side, n, paced)
	a, b := <-done[0], <-done[1]
	check(t, a)
	check(t, b)
	p1, p2 := pct(a.lat, .99), pct(b.lat, .99)
	stats := side.stats()
	runtime.GC()
	runtime.ReadMemStats(&end)
	if stalled {
		go read(2)
	}
	slow := <-done[2]
	check(t, slow)
	if rpc, ok := side.(*rpcSide); ok {
		if stalled && slow.merged == 0 {
			t.Fatal("stalled screen never coalesced")
		}
		if stats.ring != min(window, n) || stats.entries > queueSize || stats.payload > queueSize*mergeBytes {
			t.Fatalf("unbounded backlog %+v", stats)
		}
		runtime.KeepAlive(rpc)
	}
	return metrics{"fast1-p99-ms": p1, "fast2-p99-ms": p2, "worst-fast-p99-ms": max(p1, p2), "heap-growth-KiB": (float64(end.HeapAlloc) - float64(base.HeapAlloc)) / 1024, "peak-entries": float64(stats.entries), "peak-payload-B": float64(stats.payload), "retained": float64(stats.ring), "slow-merged": float64(slow.merged), "slow-losses": float64(slow.lost), "slow-duplicates": float64(slow.dup), "changes": float64(n)}
}

var cases = []string{"Fast", "History", "Resume", "ThreeControl", "ThreeSlow"}

func scenario(t testing.TB, sideName, name string, full bool) metrics {
	var n int
	switch name {
	case "Fast":
		n = 256
		if full {
			n = 120000
		}
	case "History":
		n = 64
		if full {
			n = 10000
		}
	case "Resume":
		n = 96
		if full {
			n = 5000
		}
	default:
		n = 1024
		if full {
			n = 24000
		}
	}
	past := 0
	if name == "History" {
		past = n
	}
	side := makeSide(t, sideName, past)
	switch name {
	case "Fast":
		return fast(t, side, n, full)
	case "History":
		return history(t, side, n)
	case "Resume":
		return resume(t, side, n)
	default:
		return three(t, side, n, full, strings.HasSuffix(name, "Slow"))
	}
}
func TestTransportSmoke(t *testing.T) {
	for _, name := range cases {
		for _, side := range []string{"HTTP", "RPC"} {
			t.Run(name+"/"+side, func(t *testing.T) { scenario(t, side, name, false) })
		}
	}
}
func BenchmarkTransport(b *testing.B) {
	if os.Getenv("BIV_PROTOCOL_BENCH") != "1" {
		b.Skip("set BIV_PROTOCOL_BENCH=1 for the full scenarios")
	}
	for _, name := range cases {
		for _, side := range []string{"HTTP", "RPC"} {
			b.Run(name+"/"+side, func(b *testing.B) {
				if b.N != 1 {
					b.Fatal("use -benchtime=1x; one operation is one complete workload")
				}
				for unit, v := range scenario(b, side, name, true) {
					b.ReportMetric(v, unit)
				}
			})
		}
	}
}
