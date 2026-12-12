package memory

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

type ControlMode string

const (
	MemoryOn   ControlMode = "on"
	RecallOnly ControlMode = "recall-only"
	MemoryOff  ControlMode = "off"
)

func (mode ControlMode) Validate() error {
	switch mode {
	case MemoryOn, RecallOnly, MemoryOff:
		return nil
	default:
		return fmt.Errorf("%w: memory mode must be on, recall-only or off", ErrInvalid)
	}
}

type ControlKey struct {
	Workspace string `json:"workspace"`
	SessionID string `json:"session_id"`
}

func (key ControlKey) Validate() error {
	if !safeID.MatchString(key.SessionID) {
		return fmt.Errorf("%w: memory control needs a session ID", ErrInvalid)
	}
	return validateScope("workspace", key.Workspace, false)
}

type ControlChange struct {
	ControlKey
	RequestID        string      `json:"request_id"`
	ExpectedRevision uint64      `json:"expected_revision"`
	Mode             ControlMode `json:"mode"`
}

func (change ControlChange) Validate() error {
	if err := change.ControlKey.Validate(); err != nil {
		return err
	}
	if !safeID.MatchString(change.RequestID) {
		return fmt.Errorf("%w: memory control needs a request ID", ErrInvalid)
	}
	return change.Mode.Validate()
}

type ControlState struct {
	ControlKey
	Mode        ControlMode `json:"mode"`
	MemoryScope string      `json:"memory_scope"`
	Revision    uint64      `json:"revision"`
	Time        *time.Time  `json:"time,omitempty"`
	Observed    string      `json:"observed"`
}

type ControlReceipt struct {
	ControlState
	RequestID        string `json:"request_id"`
	ExpectedRevision uint64 `json:"expected_revision"`
}

type SourceCutoff struct {
	RunID   string `json:"run_id"`
	Through uint64 `json:"through"`
	Unknown bool   `json:"unknown,omitempty"`
}

type ExcludedInput struct {
	RequestID string `json:"request_id"`
	SHA256    string `json:"sha256"`
}

type ControlRecord struct {
	Version     int             `json:"version"`
	Change      ControlChange   `json:"change"`
	MemoryScope string          `json:"memory_scope"`
	Cutoffs     []SourceCutoff  `json:"cutoffs"`
	Inputs      []ExcludedInput `json:"inputs"`
}

func (control ControlRecord) validate() error {
	if control.Version != 1 {
		return fmt.Errorf("%w: unsupported memory control version", ErrInvalid)
	}
	if err := control.Change.Validate(); err != nil {
		return err
	}
	switch control.MemoryScope {
	case "", "user", "workspace", "all":
	default:
		return fmt.Errorf("%w: invalid memory control scope", ErrInvalid)
	}
	cutoffs := map[cutoffKey]bool{}
	for _, cutoff := range control.Cutoffs {
		key := cutoffKey{cutoff.RunID, cutoff.Unknown}
		if !safeID.MatchString(cutoff.RunID) || cutoff.Through == 0 || cutoffs[key] {
			return fmt.Errorf("%w: invalid or repeated memory source cutoff", ErrInvalid)
		}
		cutoffs[key] = true
	}
	inputs := map[ExcludedInput]bool{}
	for _, input := range control.Inputs {
		if !safeID.MatchString(input.RequestID) || len(input.SHA256) != 64 ||
			strings.Trim(input.SHA256, "0123456789abcdef") != "" || inputs[input] {
			return fmt.Errorf("%w: invalid or repeated memory input exclusion", ErrInvalid)
		}
		inputs[input] = true
	}
	return nil
}

func (control *ControlRecord) clone() *ControlRecord {
	if control == nil {
		return nil
	}
	copy := *control
	copy.Cutoffs, copy.Inputs = slices.Clone(control.Cutoffs), slices.Clone(control.Inputs)
	return &copy
}

type cutoffKey struct {
	runID   string
	unknown bool
}

type controlReceiptKey struct {
	ControlKey
	requestID string
}

type ControlSnapshot struct {
	Receipt ControlReceipt
	Cutoffs []SourceCutoff
	Inputs  []ExcludedInput
}

func (record Record) controlSnapshot() ControlSnapshot {
	control := record.Control
	at := record.Time
	return ControlSnapshot{
		Receipt: ControlReceipt{ControlState: ControlState{ControlKey: control.Change.ControlKey,
			Mode: control.Change.Mode, MemoryScope: control.MemoryScope, Revision: record.Revision,
			Time: &at, Observed: "recorded"}, RequestID: control.Change.RequestID,
			ExpectedRevision: control.Change.ExpectedRevision},
		Cutoffs: slices.Clone(control.Cutoffs), Inputs: slices.Clone(control.Inputs),
	}
}
