package decisions

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/runstate"
	"github.com/bivlabs/biv/core/internal/tools"
)

const MaxApprovals = 128

const ProtectedApprovalPrefix = "effect-"

type ApprovalRequest struct {
	ID        string            `json:"id"`
	Workspace string            `json:"workspace"`
	ToolCall  provider.ToolCall `json:"tool_call"`
	SHA256    string            `json:"sha256"`
	Danger    *tools.Danger     `json:"danger,omitempty"`
}

func ApprovalDigest(workspace string, call provider.ToolCall) (string, error) {
	bound, err := json.Marshal(struct {
		Workspace string            `json:"workspace"`
		ToolCall  provider.ToolCall `json:"tool_call"`
	}{workspace, call})
	if err != nil {
		return "", err
	}
	if len(bound) > 4<<20 {
		return "", fmt.Errorf("%w: approval action exceeds 4 MiB", runstate.ErrInvalid)
	}
	return fmt.Sprintf("%x", sha256.Sum256(bound)), nil
}

func ProtectedDigest(run string, r ApprovalRequest, state string) (string, error) {
	call, err := ApprovalDigest(r.Workspace, r.ToolCall)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(struct {
		Version                     int
		Run, Challenge, Call, State string
		Effect                      *tools.Danger
	}{1, run, r.ID, call, state, r.Danger})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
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
	if !safeID.MatchString(d.RequestID) || !safeID.MatchString(d.ApprovalID) ||
		d.RequestedSequence == 0 || err != nil || len(hash) != 32 ||
		(d.Decision != "approve" && d.Decision != "deny") {
		return fmt.Errorf("%w: exact approval identity, hash and approve/deny decision required", runstate.ErrInvalid)
	}
	return nil
}
