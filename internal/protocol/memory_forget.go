package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const MemoryMarkType = "forget"

const MemoryRequestFence = "```biv-memory"

const (
	MemoryForget  = "forget"
	MemoryRestore = "restore"
	MemoryErase   = "erase"
)

const MaxMemoryRequests = 16

type MemoryRequest struct {
	Op    string `json:"op"`
	Scope string `json:"scope,omitempty"`
	Name  string `json:"name,omitempty"`
	Quote string `json:"quote,omitempty"`
}

func ParseMemoryRequests(text string) ([]MemoryRequest, bool, error) {
	block, found, err := fencedBlock(text, MemoryRequestFence, "memory request")
	if err != nil || !found {
		return nil, found, err
	}
	var report struct {
		Version  int             `json:"version"`
		Requests []MemoryRequest `json:"requests"`
	}
	decoder := json.NewDecoder(strings.NewReader(block))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&report); err != nil {
		return nil, true, fmt.Errorf("%w: memory request JSON: %v", ErrInvalid, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return nil, true, fmt.Errorf("%w: one memory request object required", ErrInvalid)
	}
	if report.Version != 1 || len(report.Requests) < 1 || len(report.Requests) > MaxMemoryRequests {
		return nil, true, fmt.Errorf("%w: memory requests need version 1 and 1..%d requests", ErrInvalid, MaxMemoryRequests)
	}
	for _, request := range report.Requests {
		if request.Op != MemoryForget && request.Op != MemoryRestore && request.Op != MemoryErase {
			return nil, true, fmt.Errorf("%w: memory request op must be forget, restore or erase", ErrInvalid)
		}
	}
	return report.Requests, true, nil
}

type MemoryForgetSource struct {
	RunID    string `json:"run_id"`
	Sequence uint64 `json:"sequence"`
	Start    int    `json:"start,omitempty"`
	End      int    `json:"end,omitempty"`
}

type MemoryForgetRequest struct {
	Scope            string              `json:"scope"`
	Workspace        string              `json:"workspace,omitempty"`
	ID               string              `json:"id,omitempty"`
	RequestID        string              `json:"request_id"`
	ExpectedRevision uint64              `json:"expected_revision,omitempty"`
	Restore          bool                `json:"restore,omitempty"`
	Source           *MemoryForgetSource `json:"source,omitempty"`
	NotifyRunID      string              `json:"notify_run_id,omitempty"`
}

func (r MemoryForgetRequest) Validate() error {
	if ValidateID(r.RequestID) != nil || r.NotifyRunID != "" && ValidateID(r.NotifyRunID) != nil {
		return fmt.Errorf("%w: a forget needs a request ID", ErrInvalid)
	}
	if r.Source == nil {
		if (MemoryKey{Scope: r.Scope, Workspace: r.Workspace, ID: r.ID}).Validate() != nil || r.ExpectedRevision == 0 {
			return fmt.Errorf("%w: a forget names a record and its current revision", ErrInvalid)
		}
		return nil
	}
	s := r.Source
	if r.Scope != "workspace" || !filepath.IsAbs(r.Workspace) || filepath.Clean(r.Workspace) != r.Workspace || r.ID != "" ||
		r.Restore || r.ExpectedRevision != 0 || ValidateID(s.RunID) != nil || s.Sequence == 0 || s.Start < 0 || s.Start >= s.End {
		return fmt.Errorf("%w: forgetting words needs a workspace and a span of one event", ErrInvalid)
	}
	return nil
}

type MemoryNotice struct {
	RunID     string `json:"run_id"`
	RequestID string `json:"request_id,omitempty"`
	Sequence  uint64 `json:"sequence,omitempty"`
	Error     string `json:"error,omitempty"`
}

type MemoryForgetResult struct {
	Entry  MemoryEntry   `json:"entry"`
	Notice *MemoryNotice `json:"notice,omitempty"`
	raw    json.RawMessage
}

func (r *MemoryForgetResult) UnmarshalJSON(data []byte) error {
	type fields MemoryForgetResult
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value.Entry.Revision == 0 || value.Notice != nil && ValidateID(value.Notice.RunID) != nil {
		return fmt.Errorf("%w: invalid forget result", ErrProtocol)
	}
	*r = MemoryForgetResult(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r MemoryForgetResult) MarshalJSON() ([]byte, error) {
	if len(r.raw) == 0 {
		type fields MemoryForgetResult
		return json.Marshal(fields(r))
	}
	return r.raw, nil
}

type MemoryErasureRequest struct {
	Records    []MemoryKey `json:"records"`
	Token      string      `json:"token,omitempty"`
	RequestID  string      `json:"request_id,omitempty"`
	OwnerInput *OwnerInput `json:"owner_input,omitempty"`
}

const MaxErasureRecords = 16

func (r MemoryErasureRequest) Validate() error {
	if len(r.Records) < 1 || len(r.Records) > MaxErasureRecords {
		return fmt.Errorf("%w: an erasure names 1..%d records", ErrInvalid, MaxErasureRecords)
	}
	seen := map[MemoryKey]bool{}
	for _, key := range r.Records {
		if key.Validate() != nil || seen[key] {
			return fmt.Errorf("%w: an erasure names distinct valid records", ErrInvalid)
		}
		seen[key] = true
	}
	confirm := r.Token != "" || r.RequestID != "" || r.OwnerInput != nil
	if confirm && (r.Token == "" || ValidateID(r.RequestID) != nil || r.OwnerInput == nil) {
		return fmt.Errorf("%w: confirming an erasure needs its token, a request ID and owner input", ErrInvalid)
	}
	return nil
}

type MemoryErasedRecord struct {
	MemoryKey
	Type      string   `json:"type"`
	Revisions []uint64 `json:"revisions"`
}

type MemoryErasedRange struct {
	Path  string `json:"path"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

type MemoryErasedEvent struct {
	RunID    string              `json:"run_id"`
	Sequence uint64              `json:"sequence"`
	Kind     string              `json:"kind"`
	SHA256   string              `json:"sha256"`
	Source   bool                `json:"source,omitempty"`
	Fields   []MemoryErasedRange `json:"fields"`
}

type MemoryErasureLeft struct {
	Source MemorySource `json:"source"`
	Reason string       `json:"reason"`
}

type MemoryErasureScope struct {
	Records   []MemoryErasedRecord `json:"records"`
	Events    []MemoryErasedEvent  `json:"events"`
	Affected  []MemoryKey          `json:"affected,omitempty"`
	Left      []MemoryErasureLeft  `json:"left,omitempty"`
	BlockedBy []string             `json:"blocked_by,omitempty"`
	SHA256    string               `json:"sha256"`
	Token     string               `json:"token,omitempty"`
	ExpiresAt *time.Time           `json:"expires_at,omitempty"`
	raw       json.RawMessage
}

func (s *MemoryErasureScope) UnmarshalJSON(data []byte) error {
	type fields MemoryErasureScope
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if len(value.Records) < 1 || len(value.Records) > MaxErasureRecords || !GoalDigest(value.SHA256) {
		return fmt.Errorf("%w: invalid erasure scope", ErrProtocol)
	}
	for _, record := range value.Records {
		if record.MemoryKey.Validate() != nil || len(record.Revisions) == 0 {
			return fmt.Errorf("%w: invalid erasure scope record", ErrProtocol)
		}
	}
	*s = MemoryErasureScope(value)
	s.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (s MemoryErasureScope) MarshalJSON() ([]byte, error) {
	if len(s.raw) == 0 {
		type fields MemoryErasureScope
		return json.Marshal(fields(s))
	}
	return s.raw, nil
}

func (s MemoryErasureScope) Keys() []MemoryKey {
	keys := make([]MemoryKey, len(s.Records))
	for i, record := range s.Records {
		keys[i] = record.MemoryKey
	}
	return keys
}

type MemoryErasureReceipt struct {
	Erasure  string        `json:"erasure"`
	SHA256   string        `json:"sha256,omitempty"`
	Records  []MemoryEntry `json:"records"`
	Events   int           `json:"events"`
	Resealed int           `json:"resealed"`
	raw      json.RawMessage
}

func (r *MemoryErasureReceipt) UnmarshalJSON(data []byte) error {
	type fields MemoryErasureReceipt
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if ValidateID(value.Erasure) != nil || len(value.Records) == 0 || value.Events < 0 || value.Resealed < 0 {
		return fmt.Errorf("%w: invalid erasure receipt", ErrProtocol)
	}
	*r = MemoryErasureReceipt(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r MemoryErasureReceipt) MarshalJSON() ([]byte, error) {
	if len(r.raw) == 0 {
		type fields MemoryErasureReceipt
		return json.Marshal(fields(r))
	}
	return r.raw, nil
}

type MemoryRequestResult struct {
	Retracted int                  `json:"retracted"`
	Restored  int                  `json:"restored"`
	Skipped   []string             `json:"skipped,omitempty"`
	Erasures  []MemoryErasureScope `json:"erasures,omitempty"`
}

func (r MemoryRequestResult) End() MemoryEndCounts {
	return MemoryEndCounts{Retracted: r.Retracted, Restored: r.Restored}
}

func (r MemoryRequestResult) Line() string { return MemoryEndLine(r.End()) }

func fencedBlock(text, fence, name string) (string, bool, error) {
	lines := strings.Split(text, "\n")
	start, found, block := -1, false, ""
	for index, line := range lines {
		line = strings.TrimSpace(line)
		if line == fence {
			if start >= 0 || found {
				return "", true, fmt.Errorf("%w: duplicate %s block", ErrInvalid, name)
			}
			start = index + 1
		} else if start >= 0 && line == "```" {
			block = strings.Join(lines[start:index], "\n")
			start, found = -1, true
		}
	}
	if !found && start < 0 {
		return "", false, nil
	}
	if start >= 0 || len(block) > 128<<10 || !utf8.ValidString(block) {
		return "", true, fmt.Errorf("%w: unfinished or oversized %s block", ErrInvalid, name)
	}
	return block, true, nil
}
