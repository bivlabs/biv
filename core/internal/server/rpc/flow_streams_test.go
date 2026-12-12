package rpc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server/rpc"
	p "github.com/bivlabs/biv/core/protocol"
)

type screenListener struct {
	net.Listener
	next func(net.Conn) net.Conn
}

func (l screenListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return l.next(c), nil
}

type pausedWrites struct {
	net.Conn
	after func(p.Message) error
}

func (c pausedWrites) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if err == nil {
		m, fault := p.Decode(b)
		if fault != nil {
			return n, fault
		}
		err = c.after(m)
	}
	return n, err
}

func TestRecordedSlowClient(t *testing.T) {
	begin, burst1, burst2 := make(chan struct{}), make(chan struct{}), make(chan struct{})
	sent1, sent2 := make(chan struct{}), make(chan struct{})
	model := streamingFunc{fn: func(ctx context.Context, emit func(string) error) (provider.Turn, error) {
		for _, group := range []struct {
			start chan struct{}
			words []string
		}{{begin, []string{"P"}}, {burst1, []string{"lant ", "mint ", "in "}}, {burst2, []string{"a ", "separate ", "pot."}}} {
			if err := waitGate(ctx, group.start); err != nil {
				return provider.Turn{}, err
			}
			for _, w := range group.words {
				if err := emit(w); err != nil {
					return provider.Turn{}, err
				}
			}
		}
		return provider.Turn{Text: "Plant mint in a separate pot."}, nil
	}}
	var nextSlow atomic.Bool
	intercept := func(raw net.Conn) net.Conn {
		if !nextSlow.Swap(false) {
			return raw
		}
		first := true
		return pausedWrites{raw, func(m p.Message) error {
			switch m.Method {
			case "item/started":
				return waitGate(t.Context(), sent1)
			case "item/delta":
				if first {
					first = false
					return waitGate(t.Context(), sent2)
				}
			}
			return nil
		}}
	}
	r := newRecording(t, bootRecording(t, recordingDir(t), model, flowCredentials{}, flowSettings{
		lang: present.English, listener: func(l net.Listener) net.Listener { return screenListener{l, intercept} },
	}))
	r.seed(t, "Planting notes", false)
	var setThreshold func(int) int
	r.before = func(s flowStep) {
		if s.Conn == "s" && s.Event == "connect" {
			setThreshold = rpc.NextScreenQueue(r.view)
			nextSlow.Store(true)
		}
	}
	deltas := 0
	r.after = func(s flowStep, got p.Message) {
		switch {
		case s.Conn == "s" && got.ID == "2":
			if setThreshold(1) != 1 {
				t.Fatal("expected exactly one new slow subscriber")
			}
			close(begin)
		case s.Conn == "s" && got.Method == "item/started":
			close(burst1)
		case s.Conn == "f" && got.Method == "item/delta":
			deltas++
			switch deltas {
			case 3:
				close(sent1)
			case 6:
				close(sent2)
			}
		case s.Conn == "s" && got.Method == "item/delta" && deltas == 3:
			close(burst2)
		}
	}
	r.run(t, "slow-client")
}

func TestRecordedResume(t *testing.T) {
	start, offline := make(chan struct{}), make(chan struct{})
	model := streamingFunc{fn: func(ctx context.Context, emit func(string) error) (provider.Turn, error) {
		if err := waitGate(ctx, start); err != nil {
			return provider.Turn{}, err
		}
		if err := emit("No "); err != nil {
			return provider.Turn{}, err
		}
		if err := waitGate(ctx, offline); err != nil {
			return provider.Turn{}, err
		}
		if err := emit("typos found."); err != nil {
			return provider.Turn{}, err
		}
		return provider.Turn{Text: "No typos found."}, nil
	}}
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	r := newRecording(t, bootRecording(t, recordingDir(t), model, flowCredentials{}, flowSettings{
		lang: present.English, clock: func() time.Time { return time.Unix(0, clock.Load()) },
	}))
	const title = "Proofread the guide"
	r.seed(t, title, false)
	boots := 0
	r.after = func(s flowStep, got p.Message) {
		switch {
		case s.Conn == "a" && s.Event == "connect":
			boots++
		case s.Conn == "b" && got.ID == "2":
			close(start)
		case s.Conn == "a" && s.Event == "disconnect" && boots == 1:
			close(offline)
		case s.Conn == "a" && s.Event == "disconnect" && boots == 2:
			witness, cut := benchRPC(t, r.flowServer, p.AttachParams{})
			for i := range 122 {
				label := fmt.Sprintf("Review %d", i)
				if i == 121 {
					label = title
				}
				r.labelRev = r.label(t, label, fmt.Sprintf("offline-%d", i), r.labelRev)
				var event p.ThreadUpdated
				m := flowRead(t, witness, "")
				if m.Method != "thread/updated" || json.Unmarshal(m.Params, &event) != nil || event.Thread.Title != label || event.Seq != cut.Seq+uint64(i)+1 {
					t.Fatal("intervening change not published", i, m)
				}
			}
			if err := witness.Close(); err != nil {
				t.Fatal(err)
			}
			clock.Add(int64(45 * time.Minute))
		case s.Conn == "a" && got.ID == "2" && boots == 3:
			r.labelRev = r.label(t, "Reviewed guide", "reviewed", r.labelRev)
		case s.Conn == "a" && boots == 3 && got.Method == "thread/updated":
			var live p.ThreadUpdated
			if err := json.Unmarshal(got.Params, &live); err != nil {
				t.Fatal(err)
			}
			_, e, err := r.engine.Event(core.RunID(r.turn), r.labelRev)
			if err != nil {
				t.Fatal(err)
			}
			audit, _ := benchRPC(t, r.flowServer, p.AttachParams{})
			list := reply[p.ThreadListResult](t, audit, "summary", "thread/list", p.ThreadListParams{Workspace: r.ws})
			if len(list.Threads) != 1 || list.Threads[0].Title != live.Thread.Title {
				t.Fatal("index and live label differ", list, live)
			}
			if !live.Thread.UpdatedAt.Equal(e.Time) || !list.Threads[0].UpdatedAt.Equal(e.Time) {
				t.Errorf("label %q at local revision %d committed at %s; live seq %d updated_at=%s, thread/list updated_at=%s",
					live.Thread.Title, e.Sequence, e.Time, live.Seq, live.Thread.UpdatedAt, list.Threads[0].UpdatedAt)
			}
		}
	}
	r.run(t, "resume")
}

func TestCompletedThreadRenameActivity(t *testing.T) {
	f := serveRecording(t, streamingFunc{fn: func(context.Context, func(string) error) (provider.Turn, error) {
		return provider.Turn{Text: "Done."}, nil
	}})
	r := newRecording(t, f)
	r.seed(t, "Original", true)
	watch, before := benchRPC(t, f, p.AttachParams{})
	event, err := f.engine.ChangeSessionLabel(f.ctx, core.SessionLabelChange{Workspace: r.ws, SessionID: core.SessionID(r.thread),
		ExpectedRevision: r.labelRev, RequestID: "rename-completed", Label: "Renamed"})
	if err != nil {
		t.Fatal(err)
	}
	m := flowRead(t, watch, "")
	var live p.ThreadUpdated
	if m.Method != "thread/updated" || json.Unmarshal(m.Params, &live) != nil || live.Seq != before.Seq+1 {
		t.Fatal("missing live rename", m)
	}
	screen, cut := benchRPC(t, f, p.AttachParams{})
	list := reply[p.ThreadListResult](t, screen, "list", "thread/list", p.ThreadListParams{Workspace: r.ws})
	if cut.Snapshot == nil || cut.Seq != live.Seq || len(cut.Snapshot.Threads) != 1 || len(list.Threads) != 1 {
		t.Fatalf("rename cut: %+v; list: %+v", cut, list)
	}
	for path, thread := range map[string]p.Thread{"live": live.Thread, "snapshot": cut.Snapshot.Threads[0], "list": list.Threads[0]} {
		if thread.ID != r.thread || thread.Title != event.SessionLabel.Label || !thread.UpdatedAt.Equal(event.Time) {
			t.Errorf("%s: got %+v; committed label %q at %s", path, thread, event.SessionLabel.Label, event.Time)
		}
	}
}
