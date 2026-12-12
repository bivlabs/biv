package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

type GoalChange struct {
	RequestID        string           `json:"request_id"`
	ExpectedControl  uint64           `json:"expected_control_revision"`
	Action           string           `json:"action"`
	Reason           string           `json:"reason,omitempty"`
	Intent           *IntentReference `json:"intent,omitempty"`
	Limits           *GoalLimits      `json:"limits,omitempty"`
	Grants           *GoalGrants      `json:"grants,omitempty"`
	Policy           *GoalPolicy      `json:"policy,omitempty"`
	ReconciledRun    string           `json:"reconciled_run,omitempty"`
	RecoveryReviewID RecoveryReviewID `json:"recovery_review_id,omitempty"`
	OwnerInput       *OwnerInput      `json:"owner_input,omitempty"`
}

func (l GoalLimits) Validate() error {
	if l.Runs < 1 || l.Runs > 100 || l.ModelCalls < 1 || l.ModelCalls > 1000 ||
		l.Repairs < 0 || l.Repairs > 10 || l.Decisions < 1 || l.Decisions > 256 || l.Deadline.IsZero() {
		return fmt.Errorf("%w: invalid goal limits", ErrInvalid)
	}
	return nil
}

func (p GoalPolicy) Validate() error {
	if !GoalDigest(p.SHA256) || len(p.Args) > 16 {
		return fmt.Errorf("%w: pinned policy digest and at most 16 arguments required", ErrInvalid)
	}
	for _, arg := range p.Args {
		if len(arg) > 1024 || !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) {
			return fmt.Errorf("%w: invalid policy argument", ErrInvalid)
		}
	}
	return nil
}

func (c GoalChange) Validate() error {
	if ValidateID(c.RequestID) != nil || c.ExpectedControl == 0 ||
		len(c.Reason) > 4096 || !utf8.ValidString(c.Reason) || strings.ContainsRune(c.Reason, 0) ||
		c.Action != "repin" && c.Intent != nil || c.Action != "budget" && c.Limits != nil ||
		c.Action != "grants" && c.Grants != nil || c.Action != "policy" && c.Policy != nil ||
		c.Action != "resume" && c.ReconciledRun != "" || c.Action != "note" && c.OwnerInput != nil ||
		c.RecoveryReviewID != "" && (c.Action != "resume" || ValidateID(string(c.RecoveryReviewID)) != nil ||
			c.ReconciledRun == "" || strings.TrimSpace(c.Reason) == "") ||
		c.OwnerInput.Validate(c.Reason) != nil {
		return fmt.Errorf("%w: goal control identity or payload is invalid", ErrInvalid)
	}
	switch c.Action {
	case "note":
		if strings.TrimSpace(c.Reason) == "" {
			return fmt.Errorf("%w: a note needs the user's text", ErrInvalid)
		}
	case "pause", "stop":
	case "resume":
		if c.ReconciledRun != "" && (ValidateID(c.ReconciledRun) != nil || strings.TrimSpace(c.Reason) == "") {
			return fmt.Errorf("%w: reconciliation requires an exact run and reason", ErrInvalid)
		}
	case "assign":
		if strings.TrimSpace(c.Reason) == "" {
			return fmt.Errorf("%w: assignment requires an operator reason", ErrInvalid)
		}
	case "repin":
		if c.Intent == nil || c.Intent.Validate() != nil {
			return fmt.Errorf("%w: exact intent reference required", ErrInvalid)
		}
	case "budget":
		if c.Limits == nil || c.Limits.Validate() != nil {
			return fmt.Errorf("%w: explicit goal limits required", ErrInvalid)
		}
	case "grants":
		if c.Grants == nil {
			return fmt.Errorf("%w: explicit goal grants required", ErrInvalid)
		}
	case "policy":
		if c.Policy == nil || c.Policy.Validate() != nil {
			return fmt.Errorf("%w: pinned policy required", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: unsupported goal control", ErrInvalid)
	}
	return nil
}

type GoalView struct {
	Goal
	raw json.RawMessage
}

func (g *GoalView) UnmarshalJSON(data []byte) error {
	type fields GoalView
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if ValidateID(value.ID) != nil || value.Sequence == 0 || value.ControlRevision == 0 ||
		value.Intent.Reference().Validate() != nil ||
		value.Intent.Change.Workspace != value.Spec.Template.Workspace || value.State == "" {
		return fmt.Errorf("%w: invalid goal snapshot identity", ErrProtocol)
	}
	*g = GoalView(value)
	g.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (g GoalView) MarshalJSON() ([]byte, error) {
	if len(g.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original goal snapshot", ErrProtocol)
	}
	return g.raw, nil
}

type GoalEvent struct {
	Version           int                    `json:"version"`
	Sequence          uint64                 `json:"sequence"`
	GoalID            string                 `json:"goal_id"`
	Kind              string                 `json:"kind"`
	Time              time.Time              `json:"time"`
	Goal              *GoalView              `json:"goal,omitempty"`
	Change            *GoalChange            `json:"change,omitempty"`
	Result            *GoalOperationResult   `json:"result,omitempty"`
	Actor             string                 `json:"actor,omitempty"`
	Human             string                 `json:"human_identity,omitempty"`
	RecoveryReviewRef *GoalRecoveryReference `json:"recovery_review_ref,omitempty"`
	raw               json.RawMessage
}

func (e *GoalEvent) UnmarshalJSON(data []byte) error {
	type fields GoalEvent
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value.Version != 1 || value.Sequence == 0 || ValidateID(value.GoalID) != nil ||
		value.Kind == "" || value.Time.IsZero() ||
		value.RecoveryReviewRef != nil && (ValidateID(value.RecoveryReviewRef.ReviewID) != nil || value.RecoveryReviewRef.ControlRevision == 0) ||
		(value.Kind == "recovery_reviewed" || value.Kind == "recovery_review_invalidated") && value.RecoveryReviewRef == nil ||
		value.Goal != nil && (value.Goal.ID != value.GoalID || value.Goal.Sequence != value.Sequence) {
		return fmt.Errorf("%w: invalid goal event identity", ErrProtocol)
	}
	*e = GoalEvent(value)
	e.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (e GoalEvent) MarshalJSON() ([]byte, error) {
	if len(e.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original goal event", ErrProtocol)
	}
	return e.raw, nil
}
