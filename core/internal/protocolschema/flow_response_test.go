package protocolschema

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bivlabs/biv/core/protocol"
)

func (c *replayConn) response(m protocol.Message, head uint64) error {
	req := c.pending[m.ID]
	if req == nil {
		return fmt.Errorf("response id %q has no pending request", m.ID)
	}
	delete(c.pending, m.ID)
	if req.cancelled && (m.Error == nil || m.Error.Code != protocol.CodeBiv ||
		m.Error.Data == nil || m.Error.Data.Kind != protocol.ErrCancelled) {
		return fmt.Errorf("cancelled %s id %q requires a cancelled error", req.method, m.ID)
	}
	if m.Error != nil {
		if data := m.Error.Data; data != nil && data.Kind == protocol.ErrAlreadyDecided {
			if m.Error.Code != protocol.CodeBiv {
				return fmt.Errorf("already_decided requires a Biv error")
			}
			if err := c.winners.check(req, data); err != nil {
				return err
			}
		}
		return checkFlowFault(m.Error)
	}
	if err := Validate(req.method, "result", m.Result); err != nil {
		return err
	}
	switch req.method {
	case "session/initialize":
		var result protocol.InitializeResult
		if err := json.Unmarshal(m.Result, &result); err != nil {
			return err
		}
		if result.Incarnation == "" {
			return fmt.Errorf("initialize result needs an incarnation")
		}
		c.incarnation = result.Incarnation
		c.initialized = true
	case "session/attach":
		var result protocol.AttachResult
		if err := json.Unmarshal(m.Result, &result); err != nil {
			return err
		}
		if result.Incarnation != c.incarnation {
			return fmt.Errorf("attach result incarnation %q differs from initialize %q", result.Incarnation, c.incarnation)
		}
		sameStart := req.incarnation == c.incarnation
		switch result.Mode {
		case protocol.AttachSnapshot:
			if result.Snapshot == nil || result.From != 0 || (c.appliedIncarnation == c.incarnation && result.Seq < c.seq) {
				return fmt.Errorf("invalid snapshot at seq %d (last %d)", result.Seq, c.seq)
			}
			c.seq = result.Seq
			c.questions = make(map[string]protocol.Question, len(result.Snapshot.Questions))
			for _, q := range result.Snapshot.Questions {
				c.questions[q.ID] = q
			}
		case protocol.AttachReplay:
			if !sameStart {
				return fmt.Errorf("attach incarnation %q differs from initialize %q; snapshot required", req.incarnation, c.incarnation)
			}
			if req.after == nil || result.From != *req.after || result.Snapshot != nil {
				return fmt.Errorf("replay from %d must match attach.after and have no snapshot", result.From)
			}
			c.replayThrough = head
		default:
			return fmt.Errorf("unknown attach mode %q", result.Mode)
		}
		c.attached = true
		c.appliedIncarnation = result.Incarnation
	case "approval/decide", "question/answer":
		var decided protocol.ErrorData
		if err := json.Unmarshal(m.Result, &decided); err != nil {
			return err
		}
		return c.winners.check(req, &decided)
	}
	return nil
}

func checkFlowFault(e *protocol.Error) error {
	switch e.Code {
	case protocol.CodeParse, protocol.CodeInvalidRequest, protocol.CodeMethodNotFound,
		protocol.CodeInvalidParams, protocol.CodeInternal:
		return nil
	case protocol.CodeBiv:
		if e.Data == nil || strings.TrimSpace(e.Data.Message) == "" {
			return fmt.Errorf("Biv error needs data.kind and a display message")
		}
		if _, ok := protocol.AdmissionReceipt(e, ""); ok {
			return nil
		}
		switch e.Data.Kind {
		case protocol.ErrNotFound, protocol.ErrAlreadyDecided, protocol.ErrConflict, protocol.ErrLimitReached,
			protocol.ErrSignedOut, protocol.ErrCancelled, protocol.ErrTooLarge, protocol.ErrUnsupportedVersion:
			return nil
		default:
			return fmt.Errorf("unknown Biv error kind %q", e.Data.Kind)
		}
	default:
		return fmt.Errorf("unknown error code %d", e.Code)
	}
}
