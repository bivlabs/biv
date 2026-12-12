package protocol

import (
	"fmt"
	"slices"
	"time"
)

type MemoryApplicabilityChange struct {
	Version          int         `json:"version"`
	Workspace        string      `json:"workspace"`
	SessionID        string      `json:"session_id"`
	ID               string      `json:"id"`
	ExpectedRevision uint64      `json:"expected_revision"`
	Digest           string      `json:"digest"`
	Token            string      `json:"token"`
	Action           string      `json:"action"`
	RequestID        string      `json:"request_id"`
	OwnerInput       *OwnerInput `json:"owner_input"`
}

func (c MemoryApplicabilityChange) Validate() error {
	if c.Version != 1 || !validMemoryWorkspace(c.Workspace) || ValidateID(c.SessionID) != nil ||
		!GoalDigest(c.ID) || !GoalDigest(c.Digest) || c.Token == "" || ValidateID(c.RequestID) != nil ||
		c.OwnerInput == nil || len(c.OwnerInput.Pasted) != 0 ||
		!slices.Contains([]string{"confirm", "declare", "dismiss", "withdraw"}, c.Action) ||
		c.Action == "dismiss" && c.ExpectedRevision != 0 || c.Action == "withdraw" && c.ExpectedRevision == 0 {
		return fmt.Errorf("%w: invalid memory applicability change", ErrInvalid)
	}
	return nil
}

type MemoryApplicabilityReceipt struct {
	Version          int    `json:"version"`
	ID               string `json:"id"`
	Scope            string `json:"scope"`
	Action           string `json:"action"`
	State            string `json:"state"`
	RequestID        string `json:"request_id"`
	ExpectedRevision uint64 `json:"expected_revision"`
	Revision         uint64 `json:"revision"`
	Digest           string `json:"digest"`
	Time             string `json:"time"`
}

func DecodeMemoryApplicabilityReceipt(data []byte, change MemoryApplicabilityChange) (MemoryApplicabilityReceipt, error) {
	var receipt MemoryApplicabilityReceipt
	if err := decodeWorkWire(data, &receipt); err != nil {
		return MemoryApplicabilityReceipt{}, fmt.Errorf("%w: invalid memory applicability receipt", ErrProtocol)
	}
	state := map[string]string{"confirm": "active", "declare": "active", "dismiss": "dismissed", "withdraw": "withdrawn"}[change.Action]
	_, timeErr := time.Parse(time.RFC3339Nano, receipt.Time)
	if timeErr != nil || receipt.Version != 1 || receipt.ID != change.ID || receipt.Scope != "user" ||
		receipt.Action != change.Action || receipt.State != state || receipt.RequestID != change.RequestID ||
		receipt.ExpectedRevision != change.ExpectedRevision || receipt.Revision <= change.ExpectedRevision || receipt.Digest != change.Digest {
		return MemoryApplicabilityReceipt{}, fmt.Errorf("%w: memory applicability receipt differs from the change", ErrProtocol)
	}
	return receipt, nil
}
