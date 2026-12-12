package protocolbench

import (
	"bufio"
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
)

type rpcSide struct {
	mu     sync.Mutex
	log    *journal
	r      replay
	subs   map[net.Conn]*queue
	past   []p.Turn
	thread p.Thread
	text   strings.Builder
	l      net.Listener
	done   sync.WaitGroup
}

func newRPC(t testing.TB, n int) *rpcSide {
	r := &rpcSide{log: newJournal(t), l: listen(t), subs: map[net.Conn]*queue{},
		thread: p.Thread{ID: threadID, Workspace: "/workspace", Title: "Summarize this change.", Turns: n}}
	for i := range n {
		run := pastRun(i)
		r.past = append(r.past, p.Turn{ID: p.TurnID(run.ID), Thread: threadID, State: p.TurnCompleted, StartedAt: run.CreatedAt, EndedAt: &run.UpdatedAt, Display: p.Display{Title: run.Request.Prompt}})
		r.thread.UpdatedAt = run.UpdatedAt
		if i == 0 {
			r.thread.CreatedAt = run.CreatedAt
		}
	}
	r.done.Go(func() {
		for {
			c, err := r.l.Accept()
			if err != nil {
				return
			}
			r.done.Go(func() { defer c.Close(); r.serve(c) })
		}
	})
	t.Cleanup(func() {
		r.l.Close()
		r.mu.Lock()
		for c, q := range r.subs {
			c.Close()
			q.stop()
		}
		r.mu.Unlock()
		r.done.Wait()
	})
	return r
}

func (r *rpcSide) publish(at time.Time, text string, must bool) {
	r.log.commit(at, text, must)
	r.mu.Lock()
	defer r.mu.Unlock()
	spec := &deltaSpec
	if must {
		spec = &completeSpec
		r.text.Reset()
	} else {
		r.text.WriteString(text)
	}
	e := r.r.append(entry{change: change{at: at, text: text, item: itemID}, spec: spec})
	for c, q := range r.subs {
		if !q.push(e) {
			c.Close()
		}
	}
}
func (r *rpcSide) snapshot() *p.Snapshot {
	s := &p.Snapshot{Threads: []p.Thread{r.thread}, Running: []p.Turn{}, Approvals: []p.Approval{}, Questions: []p.Question{}}
	if r.text.Len() > 0 {
		s.Running = append(s.Running, p.Turn{ID: runID, Thread: threadID, State: p.TurnRunning, Display: p.Display{Title: "Answering"}, Items: []p.Item{{
			ID: itemID, Turn: runID, State: p.ItemRunning, Kind: p.ItemMessage, Role: p.RoleBiv, Text: r.text.String(), Display: p.Display{Title: "Answer"},
		}}})
	}
	return s
}
func (r *rpcSide) serve(c net.Conn) {
	input := bufio.NewReader(c)
	init, _, err := readRPC(input)
	if err != nil || init.Method != "session/initialize" {
		return
	}
	var hello p.InitializeParams
	if unmarshalParams(init.Params, &hello) != nil || hello.Protocol != p.Version {
		return
	}
	if err = reply(c, init.ID, p.InitializeResult{Protocol: p.Version, Engine: p.EngineInfo{Version: "bench"}, Features: p.CommonFeatures(p.Features, hello.Features)}); err != nil {
		return
	}
	msg, _, err := readRPC(input)
	var req p.AttachParams
	if err != nil || msg.Method != "session/attach" || unmarshalParams(msg.Params, &req) != nil {
		return
	}
	q := newQueue()
	r.mu.Lock()
	result := p.AttachResult{Mode: p.AttachSnapshot, Seq: r.r.seq}
	var missed []entry
	if req.After != nil {
		var ok bool
		if missed, ok = r.r.after(*req.After, time.Now()); ok {
			result.Mode = p.AttachReplay
			result.From = *req.After
		}
	}
	if result.Mode == p.AttachSnapshot {
		result.Snapshot = r.snapshot()
	}
	r.subs[c] = q
	r.mu.Unlock()
	defer func() { r.mu.Lock(); delete(r.subs, c); r.mu.Unlock() }()
	if err := reply(c, msg.ID, result); err != nil {
		return
	}
	r.done.Go(func() { io.Copy(io.Discard, input); q.stop() })
	for _, e := range missed {
		if sendChange(c, e) != nil {
			return
		}
	}
	for {
		e, ok := q.pop()
		if !ok || sendChange(c, e) != nil {
			return
		}
	}
}
func (r *rpcSide) open(after *uint64) (*screen, error) {
	c, err := dial(context.Background(), r.l.Addr().String())
	if err != nil {
		return nil, err
	}
	s, err := attachRPC(c, after)
	if err != nil {
		c.Close()
	}
	return s, err
}
func (r *rpcSide) history() (int, int, error) {
	s, err := r.open(nil)
	if err != nil {
		return 0, 0, err
	}
	defer s.close()
	return s.snapshot.Threads[0].Turns, s.bytes, nil
}
func (r *rpcSide) stats() bounds {
	r.mu.Lock()
	defer r.mu.Unlock()
	b := bounds{ring: r.r.count}
	for _, q := range r.subs {
		q.mu.Lock()
		b.entries = max(b.entries, q.peak.entries)
		b.payload = max(b.payload, q.peak.payload)
		b.merges += q.peak.merges
		b.cuts += q.peak.cuts
		q.mu.Unlock()
	}
	return b
}
