package protocol

import (
	"encoding/json"
	"fmt"
)

type GoalRunReference struct {
	ID          string                `json:"id"`
	SessionID   string                `json:"session_id"`
	Sequence    uint64                `json:"sequence"`
	State       State                 `json:"state"`
	ParentRunID string                `json:"parent_run_id,omitempty"`
	OperationID string                `json:"operation_id"`
	Mode        string                `json:"mode"`
	Intent      *IntentReference      `json:"intent,omitempty"`
	FinalReply  *GoalReceiptReference `json:"final_reply,omitempty"`
}

type GoalPendingDecision struct {
	Kind         string               `json:"kind"`
	ID           string               `json:"id"`
	ActionSHA256 string               `json:"action_sha256"`
	Source       GoalReceiptReference `json:"source"`
}

type GoalActivity struct {
	Goal             GoalView              `json:"goal"`
	Runs             []GoalRunReference    `json:"runs"`
	PendingDecisions []GoalPendingDecision `json:"pending_decisions"`
	raw              json.RawMessage
}

func (a *GoalActivity) UnmarshalJSON(data []byte) error {
	type fields GoalActivity
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if ValidateID(value.Goal.ID) != nil || len(value.Runs) > 100 {
		return fmt.Errorf("%w: invalid goal activity", ErrProtocol)
	}
	runs := map[string]GoalRunReference{}
	for _, run := range value.Runs {
		if ValidateID(run.ID) != nil || ValidateID(run.OperationID) != nil || run.Sequence == 0 || runs[run.ID].ID != "" ||
			run.Intent == nil || run.Intent.Validate() != nil || run.Intent.ID != value.Goal.Intent.Change.ID {
			return fmt.Errorf("%w: invalid goal-owned run reference", ErrProtocol)
		}
		if ref := run.FinalReply; ref != nil && (ref.RunID != run.ID || ref.Sequence == 0 || ref.Sequence > run.Sequence || !GoalDigest(ref.SHA256)) {
			return fmt.Errorf("%w: invalid goal reply reference", ErrProtocol)
		}
		runs[run.ID] = run
	}
	seen := map[IntentEvidenceRef]bool{}
	for _, decision := range value.PendingDecisions {
		run := runs[decision.Source.RunID]
		ref := IntentEvidenceRef{RunID: decision.Source.RunID, Sequence: decision.Source.Sequence}
		if decision.Kind != "approval" && decision.Kind != "question" || ValidateID(decision.ID) != nil ||
			!GoalDigest(decision.ActionSHA256) || !GoalDigest(decision.Source.SHA256) || run.State != Running ||
			ref.Sequence == 0 || ref.Sequence > run.Sequence || seen[ref] {
			return fmt.Errorf("%w: invalid pending goal decision", ErrProtocol)
		}
		seen[ref] = true
	}
	*a = GoalActivity(value)
	a.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (a GoalActivity) MarshalJSON() ([]byte, error) {
	if len(a.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original goal activity", ErrProtocol)
	}
	return a.raw, nil
}

type GoalProposal struct {
	Source Event      `json:"source"`
	Items  []Proposal `json:"items"`
}

type GoalResult struct {
	Version    int                      `json:"version"`
	Activity   GoalActivity             `json:"activity"`
	Comparison *IntentComparisonReceipt `json:"comparison,omitempty"`
	Acceptance *Event                   `json:"acceptance,omitempty"`
	Proposals  []GoalProposal           `json:"proposals"`
	Memory     *GoalMemoryReport        `json:"memory,omitempty"`
	Inbox      *GoalInbox               `json:"inbox,omitempty"`
}
