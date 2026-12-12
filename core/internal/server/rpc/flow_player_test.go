package rpc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	p "github.com/bivlabs/biv/core/protocol"
)

type flowStep struct {
	Conn, Event, Dir string
	Msg              p.Message
}

type recording struct {
	flowServer
	ws       string
	thread   p.ThreadID
	turn     p.TurnID
	labelRev uint64
	before   func(flowStep)
	after    func(flowStep, p.Message)
}

func newRecording(t *testing.T, f flowServer) *recording {
	t.Helper()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &recording{flowServer: f, ws: ws}
}

func (r *recording) run(t *testing.T, name string) {
	t.Helper()
	name += ".jsonl"
	data, err := os.ReadFile(filepath.Join("../../../protocol/testdata/flows", name))
	if err != nil {
		t.Fatal(err)
	}
	a := flowAliases{forward: map[string]string{}, reverse: map[string]string{}}
	if err := a.bind("/work/field-notes", r.ws); err != nil {
		t.Fatal(err)
	}
	conns := map[string]*flowWire{}
	for i, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		at := fmt.Sprintf("%s:%d", name, i+1)
		var s flowStep
		if err := json.Unmarshal(line, &s); err != nil {
			t.Fatal(err)
		}
		if r.before != nil {
			r.before(s)
		}
		c := conns[s.Conn]
		var got p.Message
		switch {
		case s.Event == "connect":
			if c != nil {
				t.Fatal(at, "already connected")
			}
			conns[s.Conn] = &flowWire{peer: r.dial(t), pending: make(map[string]string)}
		case c == nil:
			t.Fatal(at, "not connected")
		case s.Event == "disconnect":
			c.finish(t)
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			delete(conns, s.Conn)
		case s.Dir == "to_engine":
			q := payload(t, s.Msg.Params).(map[string]any)
			for k, v := range q {
				switch k {
				case "incarnation", "thread", "id", "workspace", "sha256":
					if real, ok := a.forward[v.(string)]; ok {
						q[k] = real
					}
				case "after":
					n, err := v.(json.Number).Int64()
					if err != nil || !a.initialCut || n+a.seqOffset < 0 {
						t.Fatal(at, "unbound cursor")
					}
					q[k] = n + a.seqOffset
				case "revision":
					if val, ok := a.revision[v.(json.Number)]; ok {
						q[k] = val
					} else {
						t.Fatal(at, "unbound revision")
					}
				}
			}
			if s.Msg.Method == "session/initialize" {
				q["credential"] = r.issued.Token
			}
			c.send(t, s.Msg, q)
		case s.Dir == "to_screen":
			got = c.compare(t, &a, at, s.Msg)
		default:
			t.Fatal(at, "unknown recording step")
		}
		if r.after != nil {
			r.after(s, got)
		}
	}
	for _, c := range conns {
		c.finish(t)
	}
}

func waitGate(ctx context.Context, gate <-chan struct{}) error {
	select {
	case <-gate:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *recording) seed(t *testing.T, title string, terminal bool) {
	t.Helper()
	watch, _ := benchRPC(t, r.flowServer, p.AttachParams{})
	c := r.dial(t)
	c.initialize(t, r.issued.Token, p.Version)
	r.thread = reply[p.ThreadResult](t, c, "seed-thread", "thread/start", p.ThreadStartParams{Workspace: r.ws, RequestKey: "seed-thread"}).Thread.ID
	r.turn = reply[p.TurnResult](t, c, "seed-turn", "turn/start", p.TurnStartParams{Thread: r.thread, RequestKey: "seed-turn", Text: title}).Turn.ID
	for {
		m := flowRead(t, watch, "")
		if terminal && m.Method == "turn/completed" {
			break
		}
		var change p.ItemChanged
		if !terminal && m.Method == "item/completed" && json.Unmarshal(m.Params, &change) == nil && change.Item.Role == p.RoleUser {
			break
		}
	}
	r.labelRev = r.label(t, title, "seed-label", 0)
	for {
		m := flowRead(t, watch, "")
		var ch p.ThreadUpdated
		if m.Method == "thread/updated" && json.Unmarshal(m.Params, &ch) == nil && ch.Thread.Title == title {
			break
		}
	}
	if err := watch.Close(); err != nil {
		t.Fatal(err)
	}
}

func (r *recording) label(t *testing.T, title, key string, rev uint64) uint64 {
	t.Helper()
	e, err := r.engine.ChangeSessionLabel(r.ctx, core.SessionLabelChange{Workspace: r.ws, SessionID: core.SessionID(r.thread),
		RequestID: key, ExpectedRevision: rev, Label: title})
	if err != nil {
		t.Fatal(err)
	}
	return e.Sequence
}
