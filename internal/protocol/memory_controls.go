package protocol

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

const MaxMemorySources = 2048

type MemoryMode string

const (
	MemoryModeOn         MemoryMode = "on"
	MemoryModeRecallOnly MemoryMode = "recall-only"
	MemoryModeOff        MemoryMode = "off"
)

func (m MemoryMode) Valid() bool {
	return m == MemoryModeOn || m == MemoryModeRecallOnly || m == MemoryModeOff
}

type MemorySourceRef struct {
	RunID    string `json:"run_id"`
	Sequence uint64 `json:"sequence"`
}

type MemoryExtraction struct {
	SessionID string            `json:"session_id"`
	Sources   []MemorySourceRef `json:"sources"`
}

func (m MemoryExtraction) Validate() error {
	if ValidateID(m.SessionID) != nil || len(m.Sources) < 1 || len(m.Sources) > MaxMemorySources {
		return fmt.Errorf("%w: extraction needs a source session and 1..%d references", ErrInvalid, MaxMemorySources)
	}
	seen := make(map[MemorySourceRef]bool, len(m.Sources))
	for _, ref := range m.Sources {
		if ValidateID(ref.RunID) != nil || ref.Sequence == 0 || seen[ref] {
			return fmt.Errorf("%w: invalid or duplicate memory source", ErrInvalid)
		}
		seen[ref] = true
	}
	return nil
}

func (r Request) validateMemoryControls() error {
	if r.MemoryMode != "" && (!r.MemoryMode.Valid() || r.MemoryMode != MemoryModeOn && r.AllowMemoryWrite) {
		return fmt.Errorf("%w: incompatible memory mode or memory write", ErrInvalid)
	}
	if r.MemoryExtraction == nil {
		return nil
	}
	if r.Mode != "plan" || r.MaxTurns != 1 || r.AllowWrite || r.AllowExec || r.AllowMemoryWrite || r.MemoryScope != "" ||
		r.MemoryMode != "" || r.MemoryGate != nil || r.SessionID != "" || r.Fork != nil || r.Research || r.Browser != nil ||
		r.ObserveWorkspace || r.MaxTasks != 0 || r.SourceRunID != "" || r.Evidence != nil || len(r.Skills) != 0 ||
		r.AutoSkills != nil || len(r.LSPServers) != 0 || r.CodeMap || r.Goal != nil || r.Intent != nil || r.ReviewReference != nil ||
		len(r.ShellResults) != 0 || len(r.Images) != 0 || len(r.Checks) != 0 || r.OwnerInput != nil || r.IdentityDefault != "" {
		return fmt.Errorf("%w: memory extraction requires an isolated tool-less one-turn plan", ErrInvalid)
	}
	return r.MemoryExtraction.Validate()
}

func validMemoryWorkspace(workspace string) bool {
	return filepath.IsAbs(workspace) && filepath.Clean(workspace) == workspace && !strings.ContainsRune(workspace, 0)
}

type MemoryControlChange struct {
	RequestID        string     `json:"request_id"`
	ExpectedRevision uint64     `json:"expected_revision"`
	Workspace        string     `json:"workspace"`
	SessionID        string     `json:"session_id"`
	Mode             MemoryMode `json:"mode"`
}

func (c MemoryControlChange) Validate() error {
	if ValidateID(c.RequestID) != nil || !validMemoryWorkspace(c.Workspace) || ValidateID(c.SessionID) != nil || !c.Mode.Valid() {
		return fmt.Errorf("%w: invalid memory control change", ErrInvalid)
	}
	return nil
}

type MemoryControl struct {
	Workspace        string     `json:"workspace"`
	SessionID        string     `json:"session_id"`
	Mode             MemoryMode `json:"mode"`
	MemoryScope      string     `json:"memory_scope"`
	Revision         uint64     `json:"revision"`
	Time             *time.Time `json:"time,omitempty"`
	Observed         string     `json:"observed"`
	RequestID        string     `json:"request_id,omitempty"`
	ExpectedRevision *uint64    `json:"expected_revision,omitempty"`
	raw              json.RawMessage
}

func (c *MemoryControl) UnmarshalJSON(data []byte) error {
	type fields MemoryControl
	var v struct {
		fields
		Revision *uint64 `json:"revision"`
		Scope    *string `json:"memory_scope"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return fmt.Errorf("%w: memory control: %w", ErrProtocol, err)
	}
	if !validMemoryWorkspace(v.Workspace) || ValidateID(v.SessionID) != nil || !v.Mode.Valid() || v.Revision == nil || v.Scope == nil ||
		(*v.Scope != "" && *v.Scope != "workspace" && *v.Scope != "user" && *v.Scope != "all") {
		return fmt.Errorf("%w: invalid memory control", ErrProtocol)
	}
	unset := v.Observed == "default" && *v.Revision == 0 && v.Time == nil && v.Mode == MemoryModeOn
	recorded := v.Observed == "recorded" && *v.Revision > 0 && v.Time != nil && !v.Time.IsZero()
	if !unset && !recorded || (v.RequestID != "") != (v.ExpectedRevision != nil) ||
		v.ExpectedRevision != nil && (ValidateID(v.RequestID) != nil || *v.Revision <= *v.ExpectedRevision) {
		return fmt.Errorf("%w: invalid control observation or revision", ErrProtocol)
	}
	*c = MemoryControl(v.fields)
	c.Revision, c.MemoryScope, c.raw = *v.Revision, *v.Scope, append(json.RawMessage(nil), data...)
	return nil
}

func (c MemoryControl) MarshalJSON() ([]byte, error) {
	if len(c.raw) != 0 {
		return c.raw, nil
	}
	type fields MemoryControl
	return json.Marshal(fields(c))
}

type MemoryEligibilityRequest struct {
	Workspace string `json:"workspace"`
	MemoryExtraction
}

func (q MemoryEligibilityRequest) Validate() error {
	if !validMemoryWorkspace(q.Workspace) {
		return fmt.Errorf("%w: invalid source workspace", ErrInvalid)
	}
	return q.MemoryExtraction.Validate()
}

type MemorySourceStatus struct {
	MemorySourceRef
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type MemoryEligibility struct {
	Workspace       string               `json:"workspace"`
	SessionID       string               `json:"session_id"`
	Mode            MemoryMode           `json:"mode"`
	ControlRevision uint64               `json:"control_revision"`
	Sources         []MemorySourceStatus `json:"sources"`
	raw             json.RawMessage
}

func (e *MemoryEligibility) UnmarshalJSON(data []byte) error {
	type fields MemoryEligibility
	var v struct {
		fields
		Revision *uint64 `json:"control_revision"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return fmt.Errorf("%w: memory eligibility: %w", ErrProtocol, err)
	}
	if !validMemoryWorkspace(v.Workspace) || ValidateID(v.SessionID) != nil || !v.Mode.Valid() || v.Revision == nil ||
		(*v.Revision == 0 && v.Mode != MemoryModeOn) || len(v.Sources) < 1 || len(v.Sources) > MaxMemorySources {
		return fmt.Errorf("%w: invalid memory eligibility result", ErrProtocol)
	}
	for _, row := range v.Sources {
		if ValidateID(row.RunID) != nil || row.Sequence == 0 ||
			!(row.Status == "eligible" && row.Reason == "" && v.Mode == MemoryModeOn ||
				(row.Status == "excluded" || row.Status == "unknown") && strings.TrimSpace(row.Reason) != "") {
			return fmt.Errorf("%w: invalid memory source eligibility", ErrProtocol)
		}
	}
	*e = MemoryEligibility(v.fields)
	e.ControlRevision, e.raw = *v.Revision, append(json.RawMessage(nil), data...)
	return nil
}

func (e MemoryEligibility) MarshalJSON() ([]byte, error) {
	if len(e.raw) != 0 {
		return e.raw, nil
	}
	type fields MemoryEligibility
	return json.Marshal(fields(e))
}
