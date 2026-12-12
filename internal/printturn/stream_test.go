package printturn

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
)

const (
	progressThread p.ThreadID = "thread-own"
	progressTurn   p.TurnID   = "turn-own"
)

func progressNote(t *testing.T, method string, params any) conn.Event {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return conn.Event{Notification: &p.Message{JSONRPC: "2.0", Method: method, Params: raw}}
}

func progressTurnNote(t *testing.T, seq uint64, method string, turn p.TurnID, state p.TurnState) conn.Event {
	return progressNote(t, method, p.TurnChanged{Change: p.Change{Seq: seq}, Turn: p.Turn{ID: turn, Thread: progressThread, State: state}})
}

func progressDelta(t *testing.T, seq uint64, turn p.TurnID) conn.Event {
	return progressNote(t, "item/delta", p.ItemDelta{Change: p.Change{Seq: seq}, Turn: turn, Item: "item", Text: "x"})
}

func progressSeqs(t *testing.T, text string) (seqs []uint64, receipts []p.TurnReceipt) {
	t.Helper()
	scanner := bufio.NewScanner(strings.NewReader(text))
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		var line struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
			t.Fatalf("not one JSON object per line: %q", scanner.Text())
		}
		if line.Method == "" {
			var r p.TurnReceipt
			if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			receipts = append(receipts, r)
			continue
		}
		if len(receipts) != 0 {
			t.Fatalf("record after the receipt: %q", scanner.Text())
		}
		var c p.Change
		if err := json.Unmarshal(line.Params, &c); err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, c.Seq)
	}
	return seqs, receipts
}

type progressGate struct {
	entered, release chan struct{}
	once             sync.Once
	mu               sync.Mutex
	out              bytes.Buffer
}

func (g *progressGate) Write(b []byte) (int, error) {
	g.once.Do(func() { close(g.entered) })
	<-g.release
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.out.Write(b)
}

func TestProgressSlowWriterLosesNothing(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	gate := &progressGate{entered: make(chan struct{}), release: make(chan struct{})}
	s := startProgress(gate)
	const records = 500
	var want []uint64
	added := make(chan struct{})
	go func() {
		defer close(added)
		s.add(conn.Event{Attach: &p.AttachResult{Mode: p.AttachSnapshot}})
		s.add(progressTurnNote(t, 1, "turn/started", "turn-other", p.TurnRunning))
		s.add(progressTurnNote(t, 2, "turn/started", progressTurn, p.TurnRunning))
		s.bind(progressThread, progressTurn)
		want = append(want, 2)
		select {
		case <-gate.entered:
		case <-ctx.Done():
			return
		}
		seq := uint64(2)
		for i := range records {
			seq++
			if i%100 == 0 {
				s.add(progressDelta(t, seq, "turn-other"))
				seq++
			}
			s.add(progressDelta(t, seq, progressTurn))
			want = append(want, seq)
		}
		seq++
		s.add(progressTurnNote(t, seq, "turn/completed", progressTurn, p.TurnCompleted))
		want = append(want, seq)
	}()
	select {
	case <-added:
	case <-ctx.Done():
		t.Fatal("queueing a record waited on a stalled writer")
	}
	if ctx.Err() != nil {
		t.Fatal("writer never started")
	}
	close(gate.release)
	if err := s.finish(ctx, true); err != nil {
		t.Fatal(err)
	}
	receipt := p.TurnReceipt{RunReceipt: p.RunReceipt{Outcome: p.RunDone}, Turn: progressTurn, Thread: progressThread, Cut: 9}
	if err := JSON(gate, receipt); err != nil {
		t.Fatal(err)
	}
	seqs, receipts := progressSeqs(t, gate.out.String())
	if !slices.Equal(seqs, want) || len(receipts) != 1 || receipts[0].Outcome != p.RunDone {
		t.Fatalf("records %d (want %d), receipts %d", len(seqs), len(want), len(receipts))
	}
}

func TestProgressReattachPrintsNoRecordTwice(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var out bytes.Buffer
	s := startProgress(&out)
	s.add(conn.Event{Attach: &p.AttachResult{Mode: p.AttachSnapshot}})
	s.bind(progressThread, progressTurn)
	for seq := uint64(1); seq <= 3; seq++ {
		s.add(progressDelta(t, seq, progressTurn))
	}
	s.add(conn.Event{Disconnected: errors.New("dropped")})
	s.add(conn.Event{Reconnecting: true})
	s.add(conn.Event{Attach: &p.AttachResult{Mode: p.AttachReplay, From: 2, Seq: 5}})
	for seq := uint64(2); seq <= 5; seq++ {
		s.add(progressDelta(t, seq, progressTurn))
	}
	s.add(progressTurnNote(t, 6, "turn/completed", progressTurn, p.TurnCompleted))
	if err := s.finish(ctx, true); err != nil {
		t.Fatal(err)
	}
	if seqs, _ := progressSeqs(t, out.String()); !slices.Equal(seqs, []uint64{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("records after replay: %v", seqs)
	}

	var lost bytes.Buffer
	s = startProgress(&lost)
	s.add(conn.Event{Attach: &p.AttachResult{Mode: p.AttachSnapshot}})
	s.bind(progressThread, progressTurn)
	s.add(progressDelta(t, 1, progressTurn))
	s.add(conn.Event{Attach: &p.AttachResult{Mode: p.AttachSnapshot}})
	if err := s.finish(ctx, false); !errors.Is(err, ErrProgressLost) {
		t.Fatalf("snapshot reattach: %v", err)
	}
	if seqs, _ := progressSeqs(t, lost.String()); !slices.Equal(seqs, []uint64{1}) {
		t.Fatalf("records before the loss: %v", seqs)
	}
}
