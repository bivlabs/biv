package protocolschema

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/bivlabs/biv/core/protocol"
)

type flowWinners map[struct{ method, id string }]flowOutcome

type flowOutcome struct {
	revision uint64
	digest   string
	decision protocol.Decision
	answer   *protocol.Answer
	expired  bool
}

func (w flowWinners) observe(method string, raw json.RawMessage) error {
	var data protocol.ErrorData
	if err := json.Unmarshal(raw, &data); err != nil {
		return err
	}
	switch method {
	case "approval/resolved":
		return w.check(&flowRequest{method: "approval/decide", target: data.Approval.ID}, &data)
	case "question/answered":
		return w.check(&flowRequest{method: "question/answer", target: data.Question.ID}, &data)
	}
	return fmt.Errorf("unexpected resolution method %s", method)
}

func (w flowWinners) check(req *flowRequest, data *protocol.ErrorData) error {
	var state flowOutcome
	switch req.method {
	case "approval/decide":
		a := data.Approval
		if a == nil || data.Question != nil || a.ID != req.target || a.Decision == nil {
			return fmt.Errorf("%s needs the decided approval for %q", req.method, req.target)
		}
		switch *a.Decision {
		case protocol.DecisionApprove, protocol.DecisionDeny, protocol.DecisionExpired:
			state = flowOutcome{revision: a.Revision, digest: a.SHA256, decision: *a.Decision}
		default:
			return fmt.Errorf("unknown approval decision %q", *a.Decision)
		}
	case "question/answer":
		q := data.Question
		if q == nil || data.Approval != nil || q.ID != req.target || (q.Answer != nil) == q.Expired {
			return fmt.Errorf("%s needs the answered or expired question for %q", req.method, req.target)
		}
		state = flowOutcome{revision: q.Revision, digest: q.SHA256, answer: q.Answer, expired: q.Expired}
	default:
		return fmt.Errorf("unexpected already_decided for %s", req.method)
	}
	key := struct{ method, id string }{req.method, req.target}
	if prev, ok := w[key]; ok && !reflect.DeepEqual(prev, state) {
		return fmt.Errorf("%s for %q disagrees with the recorded winner", req.method, req.target)
	}
	w[key] = state
	return nil
}
