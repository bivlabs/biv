package rpc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

type streamingFunc struct {
	provider.Backend
	fn func(context.Context, func(string) error) (provider.Turn, error)
}

func (s streamingFunc) Complete(ctx context.Context, _ provider.Input, emit func(string) error) (provider.Turn, error) {
	return s.fn(ctx, emit)
}

func recoverScreen(t *testing.T, f flowServer, run core.Run, boot string, r *measuredReader, b *pacedBackend) {
	t.Helper()
	after, before := r.cursor, len(r.lat)
	begin := time.Now()
	c, cut := benchRPC(t, f, p.AttachParams{After: &after, Incarnation: boot})
	if boot == "" || cut.Incarnation != boot || cut.Seq < after {
		t.Fatalf("reconnected to a different history: after=%d attach=%+v", after, cut)
	}
	source := "replay"
	switch cut.Mode {
	case p.AttachReplay:
		if cut.From != after || cut.Snapshot != nil {
			t.Fatalf("wrong replay boundary: after=%d attach=%+v", after, cut)
		}
	case p.AttachSnapshot:
		if cut.Snapshot == nil || len(cut.Snapshot.Threads) != 1 || cut.Snapshot.Threads[0].ID != p.ThreadID(run.SessionID) {
			t.Fatal("missing thread in replacement snapshot")
		}
		turns := cut.Snapshot.Running
		source = "snapshot.running"
		if len(turns) == 0 {
			h := reply[p.ThreadReadResult](t, c, "history", "thread/read", p.ThreadReadParams{Thread: p.ThreadID(run.SessionID)})
			turns = h.Turns
			source = "snapshot+thread/read"
		}
		if len(turns) != 1 || turns[0].ID != p.TurnID(run.ID) {
			t.Fatal("missing recovering turn", run.ID)
		}
		var text string
		answers := 0
		for _, item := range turns[0].Items {
			if item.Role == p.RoleBiv && item.Kind == p.ItemMessage {
				answers++
				text = item.Text
			}
		}
		count := len(text) / 4
		if answers != 1 || len(text)%4 != 0 || count < before || count > len(b.sent) {
			t.Fatalf("invalid replacement: answers=%d bytes=%d already applied=%d", answers, len(text), before)
		}
		for i := range before {
			if text[i*4:i*4+4] != b.word(i) {
				t.Fatalf("replacement changed already-applied token %d", i)
			}
		}
		if count > before {
			if err := r.apply(b, text[4*before:], count-before); err != nil {
				t.Fatal(err)
			}
		}
		r.cursor = cut.Seq
	default:
		t.Fatalf("unknown reattach mode %q", cut.Mode)
	}
	r.err = r.rpc(c, b)
	if r.err != nil || len(r.lat) != len(b.sent) {
		t.Fatalf("incomplete recovery: applied=%d/%d err=%v", len(r.lat), len(b.sent), r.err)
	}
	t.Logf("recovery after=%d cut=%d mode=%s source=%s applied_before=%d recovered=%d total=%d duplicates=0 losses=0 recovery_ms=%.3f",
		after, cut.Seq, cut.Mode, source, before, len(r.lat)-before, len(r.lat), float64(time.Since(begin))/1e6)
}

func productionResume(t *testing.T, side string, n int) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	start, more, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
	b := &pacedBackend{sent: make([]atomic.Int64, n+1)}
	model := streamingFunc{fn: func(ctx context.Context, emit func(string) error) (provider.Turn, error) {
		var text strings.Builder
		for i := range n + 1 {
			if i < 2 {
				ch := start
				if i == 1 {
					ch = more
				}
				select {
				case <-ch:
				case <-ctx.Done():
					return provider.Turn{}, ctx.Err()
				}
			}
			word := fragments[i%len(fragments)]
			b.sent[i].Store(time.Now().UnixNano())
			if err := emit(word); err != nil {
				return provider.Turn{}, err
			}
			text.WriteString(word)
		}
		select {
		case <-finish:
			return provider.Turn{Text: text.String()}, nil
		case <-ctx.Done():
			return provider.Turn{}, ctx.Err()
		}
	}}
	f := serveRecording(t, model)
	run := benchSubmit(t, f, ws)
	witness, cut := benchRPC(t, f, p.AttachParams{})
	witnessDone := make(chan error, 1)
	go func() {
		r := measuredReader{cursor: cut.Seq}
		witnessDone <- r.rpc(witness, b)
	}()
	var first uint64
	if side == "HTTP" {
		close(start)
		err := benchHTTP(f).Events(f.ctx, run.ID, 0, func(e core.Event) error {
			if e.Kind == "text_delta" {
				first = e.Sequence
				if e.Text != fragments[0] {
					return fmt.Errorf("wrong first token %q", e.Text)
				}
				return errCaughtUp
			}
			return nil
		})
		if !errors.Is(err, errCaughtUp) {
			t.Fatal(err)
		}
	} else {
		c, a := benchRPC(t, f, p.AttachParams{})
		close(start)
		r := measuredReader{cursor: a.Seq}
		if err := r.rpc(c, &pacedBackend{sent: b.sent[:1]}); err != nil {
			t.Fatal(err)
		}
		first = r.cursor
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	close(more)
	if err := <-witnessDone; err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	r := measuredReader{lat: make([]int64, 1, n+1), cursor: first}
	if side == "HTTP" {
		err := benchHTTP(f).Events(f.ctx, run.ID, first, func(e core.Event) error {
			if e.Sequence != r.cursor+1 || e.Kind != "text_delta" {
				return fmt.Errorf("unexpected event at %d: %s", e.Sequence, e.Kind)
			}
			r.cursor = e.Sequence
			if err := r.apply(b, e.Text, 1); err != nil {
				return err
			}
			if len(r.lat) == n+1 {
				return errCaughtUp
			}
			return nil
		})
		if !errors.Is(err, errCaughtUp) {
			t.Fatal(err)
		}
	} else {
		c, a := benchRPC(t, f, p.AttachParams{After: &first, Incarnation: cut.Incarnation})
		if a.Mode != p.AttachReplay || a.From != first || a.Seq != first+uint64(n) {
			t.Fatalf("missed replay boundary: %+v, first=%d", a, first)
		}
		if err := r.rpc(c, b); err != nil {
			t.Fatal(err)
		}
	}
	elapsed := time.Since(begin)
	close(finish)
	if len(r.lat)-1 != n || r.cursor-first != uint64(n) {
		t.Fatal("incomplete catch-up", len(r.lat)-1, r.cursor-first)
	}
	t.Logf("resume side=%s changes=%d loss=0 duplicates=0 catch_up_ms=%.3f", side, n, float64(elapsed)/1e6)
}

func productionHistory(t *testing.T, n int) {
	dir := recordingDir(t)
	model := streamingFunc{fn: func(_ context.Context, emit func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "done"}, emit("done")
	}}
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var seed core.Run
	if !t.Run("seed", func(t *testing.T) {
		f := bootRecording(t, dir, model, flowCredentials{})
		seed = benchSubmit(t, f, ws)
		if err := benchHTTP(f).Events(f.ctx, seed.ID, 0, func(core.Event) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}) {
		return
	}
	dirRuns := filepath.Join(dir, "runs")
	data, err := os.ReadFile(filepath.Join(dirRuns, string(seed.ID)+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= n; i++ {
		id := fmt.Sprintf("past-%05d", i)
		clone := bytes.ReplaceAll(data, []byte(`"run_id":"`+string(seed.ID)+`"`), []byte(`"run_id":"`+id+`"`))
		clone = bytes.ReplaceAll(clone, []byte(`"id":"`+string(seed.ID)+`"`), []byte(`"id":"`+id+`"`))
		clone = bytes.ReplaceAll(clone, []byte(`"request_id":"stream"`), []byte(`"request_id":"`+id+`"`))
		clone = bytes.ReplaceAll(clone, []byte(`"session_index":1,`), []byte(fmt.Sprintf(`"session_index":%d,`, i)))
		if err := os.WriteFile(filepath.Join(dirRuns, id+".jsonl"), clone, 0600); err != nil {
			t.Fatal(err)
		}
	}
	boot := time.Now()
	f := bootRecording(t, dir, model, flowCredentials{})
	t.Logf("history turns=%d rebuild_ms=%.3f", n, float64(time.Since(boot))/1e6)
	begin := time.Now()
	var body json.RawMessage
	if err := benchHTTP(f).Call(f.ctx, "GET", "/v1/runs", nil, &body); err != nil {
		t.Fatal(err)
	}
	var runs []core.Run
	if err := json.Unmarshal(body, &runs); err != nil || len(runs) != n {
		t.Fatalf("loaded %d/%d: %v", len(runs), n, err)
	}
	index := make([]bool, n)
	for _, r := range runs {
		if r.State != core.Completed || r.SessionID != seed.SessionID || r.SessionIndex < 1 || r.SessionIndex > n || index[r.SessionIndex-1] {
			t.Fatalf("invalid recovered turn %s index=%d state=%s", r.ID, r.SessionIndex, r.State)
		}
		index[r.SessionIndex-1] = true
	}
	t.Logf("history side=HTTP turns=%d bytes=%d first_screen_ms=%.3f", n, len(body)+1, float64(time.Since(begin))/1e6)
	begin = time.Now()
	c := f.dial(t)
	h := c.initialize(t, f.issued.Token, p.Version)
	if h.Error != nil {
		t.Fatal(h.Error)
	}
	c.send(t, "cut", "session/attach", p.AttachParams{})
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	m, fault := p.Decode(line)
	var cut p.AttachResult
	if fault != nil || m.ID != "cut" || json.Unmarshal(m.Result, &cut) != nil || cut.Snapshot == nil ||
		len(cut.Snapshot.Threads) != 1 || cut.Snapshot.Threads[0].Turns != n || len(cut.Snapshot.Running) != 0 {
		t.Fatal("wrong first screen", cut, fault)
	}
	t.Logf("history side=RPC turns=%d bytes=%d first_screen_ms=%.3f", n, len(line), float64(time.Since(begin))/1e6)
}
