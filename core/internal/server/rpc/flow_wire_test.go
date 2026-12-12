package rpc_test

import (
	"encoding/json"
	"testing"

	"github.com/bivlabs/biv/core/internal/protocolschema"
	p "github.com/bivlabs/biv/core/protocol"
)

type flowWire struct {
	peer
	pending map[string]string
	queued  [2][]p.Message
}

func (w *flowWire) send(t *testing.T, m p.Message, params any) {
	t.Helper()
	if m.ID != "" {
		if _, exists := w.pending[m.ID]; exists {
			t.Fatalf("request %q already pending", m.ID)
		}
		w.pending[m.ID] = m.Method
	}
	w.peer.send(t, m.ID, m.Method, params)
}

func (w *flowWire) next(t *testing.T, want p.Message) p.Message {
	t.Helper()
	stream := func(m p.Message) int {
		if m.Method != "" {
			return 1
		}
		return 0
	}
	target := stream(want)
	for len(w.queued[target]) == 0 {
		raw, err := w.r.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		got, fault := p.Decode(raw)
		if fault != nil {
			t.Fatal(fault)
		}
		method, kind, body := got.Method, "params", got.Params
		if got.ID != "" {
			method, kind, body = w.pending[got.ID], "result", got.Result
			if method == "" || got.Method != "" {
				t.Fatalf("unsolicited or duplicate response: %s", raw)
			}
			delete(w.pending, got.ID)
			if got.Error != nil {
				var envelope struct{ Error json.RawMessage }
				if err := json.Unmarshal(raw, &envelope); err != nil {
					t.Fatal(err)
				}
				kind, body = "error", envelope.Error
			}
		}
		if err := protocolschema.Validate(method, kind, body); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		i := stream(got)
		w.queued[i] = append(w.queued[i], got)
	}
	got := w.queued[target][0]
	w.queued[target] = w.queued[target][1:]
	return got
}

func (w *flowWire) compare(t *testing.T, a *flowAliases, at string, want p.Message) p.Message {
	t.Helper()
	got := w.next(t, want)
	if got.ID != want.ID || got.Method != want.Method || (got.Error == nil) != (want.Error == nil) {
		b, _ := json.Marshal(got)
		t.Fatalf("%s: want id %q method %q error %v, got %s", at, want.ID, want.Method, want.Error, b)
	}
	switch {
	case want.Error != nil:
		wb, _ := json.Marshal(want.Error)
		gb, _ := json.Marshal(got.Error)
		a.compare(t, at, "", payload(t, wb), payload(t, gb))
	case want.Method != "":
		a.compare(t, at, "", payload(t, want.Params), payload(t, got.Params))
	default:
		a.compare(t, at, "", payload(t, want.Result), payload(t, got.Result))
	}
	return got
}

func (w *flowWire) finish(t *testing.T) {
	t.Helper()
	if len(w.pending)+len(w.queued[0])+len(w.queued[1]) != 0 {
		t.Fatalf("unmatched frames: pending %v, responses %d, notifications %d", w.pending, len(w.queued[0]), len(w.queued[1]))
	}
	id := "flow-finish"
	w.send(t, p.Message{ID: id, Method: "thread/list"}, p.ThreadListParams{})
	if m := w.next(t, p.Message{ID: id}); m.ID != id || m.Error != nil || len(w.queued[1]) != 0 {
		t.Fatalf("unexpected trailing output before %s: %+v / %d notifications", id, m, len(w.queued[1]))
	}
}
