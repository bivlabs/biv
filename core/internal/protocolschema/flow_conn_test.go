package protocolschema

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/bivlabs/biv/core/protocol"
)

type flowRequest struct {
	method      string
	after       *uint64
	incarnation string
	target      string
	cancelled   bool
}

type replayConn struct {
	open, initialized, attached bool
	pending                     map[string]*flowRequest
	seq, replayThrough          uint64
	incarnation                 string
	appliedIncarnation          string
	questions                   map[string]protocol.Question
	winners                     flowWinners
}

func (c *replayConn) event(event string) error {
	switch event {
	case "connect":
		if c.open {
			return fmt.Errorf("already connected")
		}
		*c = replayConn{open: true, seq: c.seq, pending: map[string]*flowRequest{},
			appliedIncarnation: c.appliedIncarnation, questions: c.questions, winners: c.winners}
		if c.questions == nil {
			c.questions = map[string]protocol.Question{}
		}
	case "disconnect":
		if !c.open {
			return fmt.Errorf("not connected")
		}
		if err := c.finished(); err != nil {
			return err
		}
		c.open = false
	default:
		return fmt.Errorf("unknown connection event %q", event)
	}
	return nil
}

func (c *replayConn) finished() error {
	for id, req := range c.pending {
		return fmt.Errorf("%s id %q has no response", req.method, id)
	}
	if c.seq < c.replayThrough {
		return fmt.Errorf("replay stopped at %d before observed seq %d", c.seq, c.replayThrough)
	}
	return nil
}

func (c *replayConn) message(dir string, m protocol.Message, head uint64) error {
	if !c.open || (dir != "to_engine" && dir != "to_screen") {
		return fmt.Errorf("message outside a connection or invalid direction %q", dir)
	}
	if m.Kind() == protocol.KindResponse {
		if dir != "to_screen" {
			return fmt.Errorf("response must go to screen")
		}
		return c.response(m, head)
	}
	spec, ok := protocol.Lookup(m.Method)
	if !ok {
		return fmt.Errorf("unknown method %q", m.Method)
	}
	if err := Validate(m.Method, "params", m.Params); err != nil {
		return err
	}
	switch {
	case m.Kind() == protocol.KindRequest && dir == "to_engine" && spec.Kind == protocol.Request:
		return c.request(m)
	case m.Kind() == protocol.KindNotification && dir == "to_engine" && spec.Kind == protocol.ScreenNotification:
		if m.Method == "request/cancel" {
			var cancel protocol.CancelParams
			if err := json.Unmarshal(m.Params, &cancel); err != nil {
				return err
			}
			target := c.pending[cancel.ID]
			if target == nil {
				return fmt.Errorf("cancel names no pending request %q", cancel.ID)
			}
			target.cancelled = true
		}
	case m.Kind() == protocol.KindNotification && dir == "to_screen" && spec.Kind == protocol.EngineNotification:
		return c.advance(spec, m.Params)
	default:
		return fmt.Errorf("%s has wrong message kind or direction %s", m.Method, dir)
	}
	return nil
}

func (c *replayConn) advance(spec protocol.Spec, params json.RawMessage) error {
	if !c.attached {
		return fmt.Errorf("%s before attach", spec.Name)
	}
	var change struct {
		protocol.Change
		SeqFrom *uint64 `json:"seq_from"`
	}
	if err := json.Unmarshal(params, &change); err != nil {
		return err
	}
	first := change.Seq
	if change.SeqFrom != nil {
		first = *change.SeqFrom
		if !spec.Droppable || first > change.Seq {
			return fmt.Errorf("%s invalid seq_from %d for seq %d", spec.Name, first, change.Seq)
		}
	}
	if first <= c.seq || first-c.seq != 1 {
		return fmt.Errorf("%s range %d..%d does not immediately follow %d", spec.Name, first, change.Seq, c.seq)
	}
	c.seq = change.Seq
	switch spec.Name {
	case "question/requested":
		var event protocol.QuestionChanged
		if err := json.Unmarshal(params, &event); err != nil {
			return err
		}
		c.questions[event.Question.ID] = event.Question
	case "approval/resolved", "question/answered":
		return c.winners.observe(spec.Name, params)
	}
	return nil
}

func TestMergedDeltaRange(t *testing.T) {
	c := replayConn{open: true, attached: true, seq: 9}
	send := func(first, last uint64) error {
		params, err := json.Marshal(protocol.ItemDelta{
			Change: protocol.Change{Seq: last}, SeqFrom: first,
			Turn: "turn-index", Item: "item-index", Output: "Index ready\n",
		})
		if err != nil {
			t.Fatal(err)
		}
		return c.message("to_screen", protocol.Message{Method: "item/delta", Params: params}, 0)
	}
	if err := send(10, 8); err == nil {
		t.Fatal("accepted reversed item/delta range 10..8")
	}
	if err := send(10, 12); err != nil {
		t.Fatal(err)
	}
	if err := send(0, 13); err != nil {
		t.Fatalf("single item/delta after merged range: %v", err)
	}
}

func (c *replayConn) request(m protocol.Message) error {
	if _, exists := c.pending[m.ID]; exists {
		return fmt.Errorf("duplicate pending request id %q", m.ID)
	}
	req := &flowRequest{method: m.Method}
	switch m.Method {
	case "session/initialize":
		if c.initialized || len(c.pending) > 0 {
			return fmt.Errorf("initialize must open the session")
		}
	case "session/attach":
		if !c.initialized || c.attached || len(c.pending) > 0 {
			return fmt.Errorf("attach must follow initialization")
		}
		var params protocol.AttachParams
		if err := json.Unmarshal(m.Params, &params); err != nil {
			return err
		}
		if params.After != nil && *params.After != c.seq {
			return fmt.Errorf("attach after %d, last received %d", *params.After, c.seq)
		}
		req.after = params.After
		req.incarnation = params.Incarnation
		want := c.incarnation
		if req.after != nil && c.appliedIncarnation != "" {
			want = c.appliedIncarnation
		}
		if req.incarnation != "" && req.incarnation != want {
			return fmt.Errorf("attach incarnation %q, want %q", req.incarnation, want)
		}
	default:
		if !c.attached {
			return fmt.Errorf("%s before attach", m.Method)
		}
		switch m.Method {
		case "approval/decide":
			var params protocol.ApprovalDecideParams
			if err := json.Unmarshal(m.Params, &params); err != nil {
				return err
			}
			req.target = params.ID
		case "question/answer":
			var params protocol.QuestionAnswerParams
			if err := json.Unmarshal(m.Params, &params); err != nil {
				return err
			}
			q, ok := c.questions[params.ID]
			if !ok || q.Revision != params.Revision || q.SHA256 == "" || q.SHA256 != params.SHA256 {
				return fmt.Errorf("question/answer for %q does not match the requested revision and sha256", params.ID)
			}
			req.target = params.ID
		}
	}
	c.pending[m.ID] = req
	return nil
}
