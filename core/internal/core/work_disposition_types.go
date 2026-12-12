package core

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/bivlabs/biv/core/internal/runstate"
)

var ErrWorkSourcePermission = errors.New("work result sources are not readable")

type WorkDispositionError struct {
	Code    string
	Message string
}

func (e *WorkDispositionError) Error() string { return e.Message }

func workError(code, message string) error {
	return &WorkDispositionError{Code: code, Message: message}
}

type WorkDispositionRequest struct {
	Version int             `json:"version"`
	Resume  *WorkPendingRef `json:"resume,omitempty"`
}

func (r *WorkDispositionRequest) UnmarshalJSON(raw []byte) error {
	fields, err := observationObject(raw, "version", "resume")
	if err != nil || len(fields["version"]) == 0 {
		return workError("work_disposition_invalid", "Work result options require version 1.")
	}
	type plain WorkDispositionRequest
	var value plain
	if err := json.Unmarshal(raw, &value); err != nil {
		var invalid *WorkDispositionError
		if errors.As(err, &invalid) {
			return invalid
		}
		return workError("work_disposition_invalid", "Work result options require version 1.")
	}
	if value.Version != 1 {
		return workError("work_disposition_invalid", "Work result options require version 1.")
	}
	*r = WorkDispositionRequest(value)
	return nil
}

func (r WorkDispositionRequest) clone() WorkDispositionRequest {
	if r.Resume != nil {
		copy := *r.Resume
		r.Resume = &copy
	}
	return r
}

type WorkPendingRef struct {
	RunID           RunID  `json:"run_id"`
	ReceiptSequence uint64 `json:"receipt_sequence"`
	ReceiptSHA256   string `json:"receipt_sha256"`
	ItemIndex       int    `json:"item_index"`
}

func (r *WorkPendingRef) UnmarshalJSON(raw []byte) error {
	fields, err := observationObject(raw, "run_id", "receipt_sequence", "receipt_sha256", "item_index")
	if err != nil || len(fields) != 4 {
		return workError("work_resume_invalid", "A pending item needs its exact receipt and item index.")
	}
	type plain WorkPendingRef
	var value plain
	if err := json.Unmarshal(raw, &value); err != nil {
		return workError("work_resume_invalid", "A pending item reference is invalid.")
	}
	*r = WorkPendingRef(value)
	return r.validate()
}

func (r WorkPendingRef) validate() error {
	if !safeID.MatchString(string(r.RunID)) || r.ReceiptSequence == 0 ||
		!runstate.ValidSHA256(r.ReceiptSHA256) || r.ItemIndex < 0 {
		return workError("work_resume_invalid", "A pending item needs its exact receipt and item index.")
	}
	return nil
}

func validateWorkDisposition(request Request) error {
	option := request.WorkDisposition
	if option.Version == 0 && option.Resume == nil {
		return nil
	}
	if option.Version != 1 || request.Goal != nil || request.ReviewReference != nil ||
		request.MemoryExtraction != nil || request.MemoryGate != nil || len(request.Checks) != 0 ||
		request.Import != nil || request.SourceRunID != "" || request.SourceSequence != 0 ||
		request.Mode != "work" && request.Mode != "plan" {
		return workError("work_disposition_invalid", "Work results apply only to ordinary top-level work or planning.")
	}
	if option.Resume != nil {
		if request.Fork != nil {
			return workError("work_resume_invalid", "Resume a pending item without forking its history.")
		}
		return option.Resume.validate()
	}
	return nil
}

type WorkEventRef struct {
	RunID    RunID  `json:"run_id"`
	Sequence uint64 `json:"sequence"`
	SHA256   string `json:"sha256"`
}

type WorkSpan struct {
	Text  string `json:"text"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

type WorkRemainingItem struct {
	Text   WorkSpan `json:"text"`
	Reason WorkSpan `json:"reason"`
}

type WorkDecisionRef struct {
	Source     string        `json:"source"`
	Ref        WorkEventRef  `json:"ref"`
	Text       string        `json:"text"`
	Start      int           `json:"start"`
	End        int           `json:"end"`
	Field      string        `json:"field"`
	Provenance string        `json:"provenance"`
	Question   *WorkEventRef `json:"question,omitempty"`
	ToolCallID string        `json:"tool_call_id,omitempty"`
	ChoiceID   string        `json:"choice_id,omitempty"`
}

type WorkEvidenceRef struct {
	Ref        WorkEventRef  `json:"ref"`
	ToolCallID string        `json:"tool_call_id"`
	Kind       string        `json:"kind"`
	Outcome    string        `json:"outcome"`
	ExitCode   *int          `json:"exit_code,omitempty"`
	Started    *WorkEventRef `json:"started,omitempty"`
}

type WorkResolutionClaim struct {
	Item      WorkPendingRef `json:"item"`
	Statement WorkSpan       `json:"statement"`
}

type WorkResolutionBlock struct {
	Code string         `json:"code"`
	Refs []WorkEventRef `json:"refs"`
}

type WorkRepairRef struct {
	Kind    string       `json:"kind"`
	Earlier WorkEventRef `json:"earlier"`
	Later   WorkEventRef `json:"later"`
}

type WorkResolutionCheck struct {
	State    string                `json:"state"`
	Blockers []WorkResolutionBlock `json:"blockers"`
	Repairs  []WorkRepairRef       `json:"repairs"`
	Through  []WorkEventRef        `json:"through"`
}

type WorkDisposition struct {
	Version    int                  `json:"version"`
	Origin     string               `json:"origin"`
	Final      WorkEventRef         `json:"final"`
	Kind       string               `json:"kind"`
	Summary    WorkSpan             `json:"summary"`
	Reason     *WorkSpan            `json:"reason,omitempty"`
	Remaining  []WorkRemainingItem  `json:"remaining"`
	Decisions  []WorkDecisionRef    `json:"decisions"`
	Evidence   []WorkEvidenceRef    `json:"evidence"`
	Resolves   *WorkResolutionClaim `json:"resolves,omitempty"`
	Resolution *WorkResolutionCheck `json:"resolution,omitempty"`
}

type WorkAttempt struct {
	RunID               RunID  `json:"run_id"`
	State               State  `json:"state"`
	DispositionSequence uint64 `json:"disposition_sequence,omitempty"`
}

type PendingWorkItem struct {
	Ref           WorkPendingRef    `json:"ref"`
	Workspace     string            `json:"workspace"`
	SessionID     SessionID         `json:"session_id"`
	Kind          string            `json:"kind"`
	Final         WorkEventRef      `json:"final"`
	Item          WorkRemainingItem `json:"item"`
	ResumeState   string            `json:"resume_state"`
	LatestAttempt *WorkAttempt      `json:"latest_attempt,omitempty"`
}

type PendingWork struct {
	Version    int               `json:"version"`
	ObservedAt time.Time         `json:"observed_at"`
	Items      []PendingWorkItem `json:"items"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

type WorkAccess struct {
	Run    func(RunID) bool
	Commit func(context.Context, func() error) error
}

func (a WorkAccess) commit(ctx context.Context, write func() error) error {
	if a.Commit != nil {
		return a.Commit(ctx, write)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return write()
}
