package protocol

import (
	"fmt"
	"path/filepath"
)

type WorkspaceHolds struct {
	Held        bool   `json:"held"`
	ServiceWide bool   `json:"service_wide"`
	Holds       []Hold `json:"holds"`
}

type Hold struct {
	Kind       string        `json:"kind"`
	ID         string        `json:"id"`
	Workspace  string        `json:"workspace"`
	SessionID  string        `json:"session_id,omitempty"`
	Releasable bool          `json:"releasable"`
	BlockedBy  []HoldBlocker `json:"blocked_by,omitempty"`
}

type HoldBlocker struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Action    string `json:"action,omitempty"`
	Revision  uint64 `json:"revision,omitempty"`
	Label     string `json:"label,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

func (h WorkspaceHolds) Validate() error {
	for _, hold := range h.Holds {
		if hold.Kind != "run" && hold.Kind != "process" || ValidateID(hold.ID) != nil || !filepath.IsAbs(hold.Workspace) {
			return fmt.Errorf("%w: invalid workspace hold", ErrProtocol)
		}
	}
	return nil
}

type HoldRelease struct {
	RequestID  string      `json:"request_id"`
	Workspace  string      `json:"workspace"`
	Kind       string      `json:"kind"`
	ID         string      `json:"id"`
	OwnerInput *OwnerInput `json:"owner_input"`
}

func (r HoldRelease) Validate() error {
	if ValidateID(r.RequestID) != nil || !filepath.IsAbs(r.Workspace) || r.Kind != "run" && r.Kind != "process" ||
		ValidateID(r.ID) != nil || r.OwnerInput == nil || len(r.OwnerInput.Pasted) > 0 {
		return fmt.Errorf("%w: invalid hold release", ErrInvalid)
	}
	return nil
}

type HoldReleaseReceipt struct {
	Release HoldReleaseRecord `json:"release"`
	Held    bool              `json:"held"`
}

type HoldReleaseRecord struct {
	RequestID string `json:"request_id"`
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
}
