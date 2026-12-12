package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

type ApprovalAction struct {
	ID        string          `json:"id"`
	Workspace string          `json:"workspace"`
	ToolCall  json.RawMessage `json:"tool_call"`
	SHA256    string          `json:"sha256"`
	Danger    *ApprovalDanger `json:"danger,omitempty"`
}

type ApprovalDanger struct {
	Class   string         `json:"class"`
	Summary string         `json:"summary"`
	Targets []DangerTarget `json:"targets,omitempty"`
	Sends   bool           `json:"sends,omitempty"`
	More    int            `json:"more,omitempty"`
}

type DangerTarget struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	Count int    `json:"count,omitempty"`
}

type ApprovalDecision struct {
	RequestID         string `json:"request_id"`
	ApprovalID        string `json:"approval_id"`
	RequestedSequence uint64 `json:"requested_sequence"`
	SHA256            string `json:"sha256"`
	Decision          string `json:"decision"`
}

func (d ApprovalDecision) Validate() error {
	hash, err := hex.DecodeString(d.SHA256)
	if ValidateID(d.RequestID) != nil || ValidateID(d.ApprovalID) != nil ||
		d.RequestedSequence == 0 || err != nil || len(hash) != 32 ||
		(d.Decision != "approve" && d.Decision != "deny") {
		return fmt.Errorf("%w: approval requires exact identity, sequence, digest and approve/deny decision", ErrInvalid)
	}
	return nil
}

func DecodeApproval(event Event) (ApprovalAction, error) {
	var fields struct {
		Approval *ApprovalAction `json:"approval"`
	}
	if err := json.Unmarshal(event.raw, &fields); err != nil {
		return ApprovalAction{}, fmt.Errorf("%w: approval event: %v", ErrProtocol, err)
	}
	if event.Kind != "approval_requested" || fields.Approval == nil {
		return ApprovalAction{}, fmt.Errorf("%w: missing approval request", ErrProtocol)
	}
	a := *fields.Approval
	var call struct {
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if ValidateID(a.ID) != nil || (DraftKey{Workspace: a.Workspace}).Validate() != nil ||
		json.Unmarshal(a.ToolCall, &call) != nil || call.ID == "" || call.Name == "" ||
		len(call.Arguments) == 0 || string(call.Arguments) == "null" {
		return ApprovalAction{}, fmt.Errorf("%w: invalid approval action", ErrProtocol)
	}
	bound, err := json.Marshal(struct {
		Workspace string          `json:"workspace"`
		ToolCall  json.RawMessage `json:"tool_call"`
	}{a.Workspace, a.ToolCall})
	if err != nil || len(bound) > 4<<20 || fmt.Sprintf("%x", sha256.Sum256(bound)) != a.SHA256 {
		return ApprovalAction{}, fmt.Errorf("%w: approval digest differs from exact action", ErrProtocol)
	}
	return a, nil
}

func DecodeApprovalDecision(event Event) (ApprovalDecision, error) {
	var fields struct {
		Decision *ApprovalDecision `json:"approval_decision"`
	}
	if err := json.Unmarshal(event.raw, &fields); err != nil {
		return ApprovalDecision{}, fmt.Errorf("%w: approval decision: %v", ErrProtocol, err)
	}
	if event.Kind != "approval_decided" || fields.Decision == nil || fields.Decision.Validate() != nil ||
		fields.Decision.RequestedSequence >= event.Sequence {
		return ApprovalDecision{}, fmt.Errorf("%w: invalid approval decision receipt", ErrProtocol)
	}
	return *fields.Decision, nil
}

type Approval struct {
	ID        string         `json:"id"`
	RunID     string         `json:"run_id"`
	State     string         `json:"state"`
	Requested Event          `json:"requested"`
	Decided   *Event         `json:"decided,omitempty"`
	Action    ApprovalAction `json:"-"`
	raw       json.RawMessage
}

func (a *Approval) UnmarshalJSON(data []byte) error {
	type fields Approval
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: approval record: %v", ErrProtocol, err)
	}
	action, err := DecodeApproval(value.Requested)
	if err != nil {
		return err
	}
	if value.ID != action.ID || value.RunID != value.Requested.RunID {
		return fmt.Errorf("%w: approval record identity mismatch", ErrProtocol)
	}
	switch value.State {
	case "pending", "expired":
		if value.Decided != nil {
			return fmt.Errorf("%w: undecided approval has a decision", ErrProtocol)
		}
	case "approved", "denied":
		if value.Decided == nil {
			return fmt.Errorf("%w: decided approval lacks its event", ErrProtocol)
		}
		decision, err := DecodeApprovalDecision(*value.Decided)
		if err != nil || value.Decided.RunID != value.RunID || decision.ApprovalID != value.ID ||
			decision.RequestedSequence != value.Requested.Sequence || decision.SHA256 != action.SHA256 ||
			(value.State == "approved") != (decision.Decision == "approve") {
			return fmt.Errorf("%w: approval decision differs from request", ErrProtocol)
		}
	default:
		return fmt.Errorf("%w: invalid approval state", ErrProtocol)
	}
	*a = Approval(value)
	a.Action = action
	a.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (a Approval) MarshalJSON() ([]byte, error) {
	if len(a.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original approval record", ErrProtocol)
	}
	return a.raw, nil
}
