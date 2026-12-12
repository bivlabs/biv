package rpc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/client"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/server/rpc"
	p "github.com/bivlabs/biv/core/protocol"
)

var fragments = [...]string{"this", " is ", "some", "text"}

type pacedBackend struct {
	provider.Backend
	start  chan struct{}
	sent   []atomic.Int64
	pace   bool
	sample func()
	words  []string
}

func (b *pacedBackend) word(i int) string {
	if b.words != nil {
		return b.words[i]
	}
	return fragments[i%len(fragments)]
}

func (b *pacedBackend) Complete(ctx context.Context, _ provider.Input, emit func(string) error) (provider.Turn, error) {
	select {
	case <-b.start:
	case <-ctx.Done():
		return provider.Turn{}, ctx.Err()
	}
	var answer strings.Builder
	origin := time.Now()
	ticker := time.NewTicker(time.Second / 2000)
	defer ticker.Stop()
	for i := 0; i < len(b.sent); {
		due := len(b.sent)
		if b.pace {
			select {
			case <-ctx.Done():
				return provider.Turn{}, ctx.Err()
			case tick := <-ticker.C:
				due = min(due, int(tick.Sub(origin)/(time.Second/2000)))
			}
		}
		for ; i < due; i++ {
			word := b.word(i)
			b.sent[i].Store(time.Now().UnixNano())
			if err := emit(word); err != nil {
				return provider.Turn{}, err
			}
			if b.sample != nil && i%256 == 0 {
				b.sample()
			}
			answer.WriteString(word)
		}
	}
	return provider.Turn{Text: answer.String()}, nil
}

type measuredReader struct {
	lat    []int64
	cursor uint64
	merged int
	err    error
}

func (r *measuredReader) apply(b *pacedBackend, text string, n int) error {
	now := time.Now().UnixNano()
	if n < 1 || len(text) != 4*n || len(r.lat)+n > len(b.sent) {
		return fmt.Errorf("invalid token range: offset=%d count=%d bytes=%d", len(r.lat), n, len(text))
	}
	for j := range n {
		i := len(r.lat)
		stamp := b.sent[i].Load()
		if stamp == 0 || text[j*4:j*4+4] != b.word(i) {
			return fmt.Errorf("wrong token at offset %d", i)
		}
		r.lat = append(r.lat, now-stamp)
	}
	return nil
}

func (r *measuredReader) rpc(c peer, b *pacedBackend) error {
	for len(r.lat) < len(b.sent) {
		line, err := c.r.ReadBytes('\n')
		if err != nil {
			return err
		}
		m, fault := p.Decode(line)
		if fault != nil {
			return fault
		}
		var d p.ItemDelta
		var pos struct {
			Seq  uint64 `json:"seq"`
			From uint64 `json:"seq_from"`
		}
		if err := json.Unmarshal(m.Params, &pos); err != nil {
			return err
		}
		first := pos.From
		if first == 0 {
			first = pos.Seq
		}
		if first != r.cursor+1 || pos.Seq < first {
			return fmt.Errorf("cursor %d followed by %d..%d", r.cursor, first, pos.Seq)
		}
		switch m.Method {
		case "item/started":
			var v p.ItemChanged
			if err := json.Unmarshal(m.Params, &v); err != nil {
				return err
			}
			if v.Item.Role == p.RoleBiv {
				if err := r.apply(b, v.Item.Text, 1); err != nil {
					return err
				}
			}
		case "item/delta":
			if err := json.Unmarshal(m.Params, &d); err != nil {
				return err
			}
			if err := r.apply(b, d.Text, int(pos.Seq-first+1)); err != nil {
				return err
			}
			r.merged += int(pos.Seq - first)
		case "turn/completed":
			return fmt.Errorf("turn completed after %d tokens", len(r.lat))
		}
		r.cursor = pos.Seq
	}
	return nil
}

func benchHTTP(f flowServer) *client.Client {
	return client.NewWithToken(server.Socket(filepath.Dir(f.socket)), f.issued.Token)
}

func benchSubmit(t *testing.T, f flowServer, ws string) core.Run {
	t.Helper()
	var r core.Run
	err := benchHTTP(f).Call(f.ctx, "POST", "/v1/runs", core.Request{RequestID: "stream", Workspace: ws, Mode: "work",
		Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture", Prompt: "Reply.", MaxTurns: 1}, &r)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func benchRPC(t *testing.T, f flowServer, attach p.AttachParams) (peer, p.AttachResult) {
	t.Helper()
	c := f.dial(t)
	h := c.initialize(t, f.issued.Token, p.Version)
	if h.Error != nil {
		t.Fatal(h.Error)
	}
	c.send(t, "cut", "session/attach", attach)
	m := c.receive(t)
	var a p.AttachResult
	if m.ID != "cut" || m.Error != nil || json.Unmarshal(m.Result, &a) != nil {
		t.Fatalf("attach: %+v", m)
	}
	return c, a
}

func cpuSeconds() float64 {
	var u syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
		panic(err)
	}
	return float64(u.Stime.Nano()+u.Utime.Nano()) / 1e9
}

type writeObserver struct {
	net.Listener
	failure func(error)
}

func (o writeObserver) Accept() (net.Conn, error) {
	c, err := o.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return observedWrite{c, o.failure}, nil
}

type observedWrite struct {
	net.Conn
	failure func(error)
}

func (c observedWrite) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if err != nil {
		c.failure(err)
	}
	return n, err
}

func productionStream(t *testing.T, side string, n, screens int, stall, full bool) {
	b := &pacedBackend{start: make(chan struct{}), sent: make([]atomic.Int64, n), pace: full}
	if screens == 3 {
		b.words = make([]string, n)
		for i := range b.words {
			b.words[i] = fmt.Sprintf("%04x", i)
		}
	}
	cfg := flowSettings{}
	if side == "RPC" && stall {
		cfg.listener = func(l net.Listener) net.Listener {
			return writeObserver{l, func(err error) { t.Logf("socket write failed: %v", err) }}
		}
	}
	f := bootRecording(t, recordingDir(t), b, flowCredentials{}, cfg)
	var high [4]atomic.Int64
	if screens == 3 && side == "RPC" {
		b.sample = func() {
			a, b, c, d := rpc.ObserveBacklog(f.view)
			for i, v := range []int{a, b, c, d} {
				high[i].Store(max(high[i].Load(), int64(v)))
			}
		}
	}
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := benchSubmit(t, f, ws)
	release := make(chan struct{})
	gate := func(i int) error {
		if i == 2 && stall {
			select {
			case <-release:
			case <-f.ctx.Done():
				return f.ctx.Err()
			}
		}
		return nil
	}
	readers := make([]chan measuredReader, screens)
	var stalled peer
	var incarnation string
	ready := make(chan struct{}, screens)
	for i := range screens {
		readers[i] = make(chan measuredReader, 1)
		r := measuredReader{lat: make([]int64, 0, n)}
		if side == "RPC" {
			c, cut := benchRPC(t, f, p.AttachParams{})
			if i == 2 && stall {
				stalled, incarnation = c, cut.Incarnation
			}
			if err := c.Conn.(*net.UnixConn).SetReadBuffer(8192); err != nil {
				t.Fatal(err)
			}
			r.cursor = cut.Seq
			go func() {
				ready <- struct{}{}
				r.err = gate(i)
				if r.err == nil {
					r.err = r.rpc(c, b)
				}
				readers[i] <- r
			}()
		} else {
			go func() {
				r.err = benchHTTP(f).Events(f.ctx, run.ID, 0, func(e core.Event) error {
					if e.Sequence != r.cursor+1 {
						return fmt.Errorf("missing HTTP event at %d", r.cursor+1)
					}
					r.cursor = e.Sequence
					if e.Sequence == 1 {
						ready <- struct{}{}
						if err := gate(i); err != nil {
							return err
						}
					}
					if e.Kind != "text_delta" {
						return nil
					}
					if err := r.apply(b, e.Text, 1); err != nil {
						return err
					}
					if len(r.lat) == n {
						return errCaughtUp
					}
					return nil
				})
				if errors.Is(r.err, errCaughtUp) {
					r.err = nil
				}
				readers[i] <- r
			}()
		}
	}
	for range screens {
		select {
		case <-ready:
		case <-f.ctx.Done():
			t.Fatal("screen not ready", f.ctx.Err())
		}
	}
	runtime.GC()
	var start, end runtime.MemStats
	runtime.ReadMemStats(&start)
	cpu := cpuSeconds()
	begin := time.Now()
	close(b.start)
	for i := range screens {
		if i == 2 {
			entries, bytes, retained, replay := rpc.ObserveBacklog(f.view)
			t.Logf("backlog side=%s stalled=%t entries=%d bytes=%d ring=%d ring_bytes=%d", side, stall, entries, bytes, retained, replay)
			t.Logf("sampled backlog maxima: entries=%d bytes=%d replay_entries=%d replay_bytes=%d", high[0].Load(), high[1].Load(), high[2].Load(), high[3].Load())
			if max(int64(entries), high[0].Load()) > 32 || max(int64(bytes), high[1].Load()) > 256<<10 ||
				max(int64(retained), high[2].Load()) > 20000 || max(int64(replay), high[3].Load()) > 64<<20 {
				t.Error("view exceeded its configured caps")
			}
			close(release)
		}
		r := <-readers[i]
		if i == 2 && stall && side == "RPC" && errors.Is(r.err, io.EOF) {
			if err := stalled.Close(); err != nil {
				t.Fatal(err)
			}
			recoverScreen(t, f, run, incarnation, &r, b)
		}
		if r.err != nil || len(r.lat) != n {
			t.Errorf("delivery side=%s screen=%d received=%d/%d err=%v", side, i, len(r.lat), n, r.err)
			continue
		}
		slices.Sort(r.lat)
		t.Logf("delivery side=%s screen=%d stalled=%t n=%d merged=%d p50_ms=%.3f p99_ms=%.3f",
			side, i, stall, n, r.merged, float64(r.lat[(n-1)/2])/1e6, float64(r.lat[(99*n+99)/100-1])/1e6)
	}
	elapsed := time.Since(begin)
	runtime.ReadMemStats(&end)
	t.Logf("cost side=%s screens=%d stalled=%t elapsed=%s cpu_s=%.3f allocs/delta=%.2f B/delta=%.2f",
		side, screens, stall, elapsed, cpuSeconds()-cpu, float64(end.Mallocs-start.Mallocs)/float64(n), float64(end.TotalAlloc-start.TotalAlloc)/float64(n))
}

var errCaughtUp = errors.New("caught up")

func TestProductionPaths(t *testing.T) {
	full := os.Getenv("BIV_PROTOCOL_BENCH") == "1"
	fast, three, history, missed := 32, 48, 8, 16
	if full {
		fast, three, history, missed = 120000, 24000, 10000, 5000
	}
	for _, side := range []string{"HTTP", "RPC"} {
		t.Run("Fast/"+side, func(t *testing.T) { productionStream(t, side, fast, 1, false, full) })
	}
	t.Run("History", func(t *testing.T) { productionHistory(t, history) })
	for _, side := range []string{"HTTP", "RPC"} {
		t.Run("Resume/"+side, func(t *testing.T) { productionResume(t, side, missed) })
		for _, stall := range []bool{false, true} {
			t.Run(fmt.Sprintf("Three/%s/stall=%t", side, stall), func(t *testing.T) { productionStream(t, side, three, 3, stall, full) })
		}
	}
}
