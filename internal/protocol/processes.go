package protocol

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type ProcessStart struct {
	RequestID string   `json:"request_id"`
	Argv      []string `json:"argv"`
	Timeout   int      `json:"timeout_seconds"`
	PTY       bool     `json:"pty,omitempty"`
	Cols      int      `json:"cols,omitempty"`
	Rows      int      `json:"rows,omitempty"`
	Keep      bool     `json:"keep,omitempty"`
}

func (r ProcessStart) Validate() error {
	if err := ValidateID(r.RequestID); err != nil {
		return err
	}
	if len(r.Argv) == 0 || r.Argv[0] == "" || r.Timeout < 0 || r.Timeout > 86400 ||
		r.PTY && !validTerminalSize(r.Cols, r.Rows) || !r.PTY && (r.Cols != 0 || r.Rows != 0) {
		return fmt.Errorf("%w: invalid process command, timeout or PTY dimensions", ErrInvalid)
	}
	size := 0
	for _, arg := range r.Argv {
		size += len(arg)
		if strings.ContainsRune(arg, 0) || !utf8.ValidString(arg) {
			return ErrInvalid
		}
	}
	if size > 64<<10 {
		return fmt.Errorf("%w: process argv exceeds 64 KiB", ErrInvalid)
	}
	return nil
}

func validTerminalSize(cols, rows int) bool {
	return cols >= 1 && cols <= 500 && rows >= 1 && rows <= 200
}

type Process struct {
	ID    string `json:"id"`
	State State  `json:"state"`
	Owner struct {
		RunID         string  `json:"run_id"`
		SessionID     string  `json:"session_id"`
		Workspace     string  `json:"workspace"`
		ExecutionPath *string `json:"execution_path,omitempty"`
	} `json:"owner"`
	Request       ProcessStart `json:"request"`
	ExitCode      *int         `json:"exit_code"`
	Error         string       `json:"error,omitempty"`
	DroppedBytes  int64        `json:"dropped_bytes"`
	Sequence      uint64       `json:"sequence"`
	Cols          int          `json:"cols,omitempty"`
	Rows          int          `json:"rows,omitempty"`
	ExecutionPath *string      `json:"execution_path,omitempty"`
	raw           json.RawMessage
}

func (p *Process) UnmarshalJSON(data []byte) error {
	type fields Process
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: process: %v", ErrProtocol, err)
	}
	if ValidateID(value.ID) != nil || value.Sequence == 0 || value.Request.Validate() != nil ||
		!filepath.IsAbs(value.Owner.Workspace) || value.DroppedBytes < 0 ||
		validateExecutionPath(value.ExecutionPath) != nil || validateExecutionPath(value.Owner.ExecutionPath) != nil ||
		ValidateID(value.Owner.RunID) != nil || value.Owner.SessionID != "" && ValidateID(value.Owner.SessionID) != nil ||
		(value.Cols != 0 || value.Rows != 0) && (!value.Request.PTY || !validTerminalSize(value.Cols, value.Rows)) {
		return fmt.Errorf("%w: invalid process record", ErrProtocol)
	}
	switch value.State {
	case Running, Completed, Failed, Cancelled, Interrupted:
	default:
		return fmt.Errorf("%w: invalid process state", ErrProtocol)
	}
	*p = Process(value)
	p.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (p Process) MarshalJSON() ([]byte, error) {
	if len(p.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original process record", ErrProtocol)
	}
	return p.raw, nil
}

type ProcessInput struct {
	RequestID string `json:"request_id"`
	Data      []byte `json:"data,omitempty"`
	EOF       bool   `json:"eof,omitempty"`
}

type ProcessResize struct {
	RequestID string `json:"request_id"`
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
}

type ProcessReceipt struct {
	ProcessID string `json:"process_id"`
	RequestID string `json:"request_id"`
	Sequence  uint64 `json:"sequence"`
	raw       json.RawMessage
}

func (r *ProcessReceipt) UnmarshalJSON(data []byte) error {
	type fields ProcessReceipt
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: process receipt: %v", ErrProtocol, err)
	}
	if ValidateID(value.ProcessID) != nil || ValidateID(value.RequestID) != nil || value.Sequence == 0 {
		return fmt.Errorf("%w: invalid process receipt", ErrProtocol)
	}
	*r = ProcessReceipt(value)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (r ProcessReceipt) MarshalJSON() ([]byte, error) {
	if len(r.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original process receipt", ErrProtocol)
	}
	return r.raw, nil
}

type ProcessEvent struct {
	ProcessID string   `json:"process_id"`
	Sequence  uint64   `json:"sequence"`
	Kind      string   `json:"kind"`
	Process   *Process `json:"process,omitempty"`
	Data      []byte   `json:"data,omitempty"`
	Error     string   `json:"error,omitempty"`
	raw       json.RawMessage
}

func (e *ProcessEvent) UnmarshalJSON(data []byte) error {
	type fields ProcessEvent
	var value fields
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: process event: %v", ErrProtocol, err)
	}
	if ValidateID(value.ProcessID) != nil || value.Sequence == 0 || value.Kind == "" ||
		value.Process != nil && value.Process.ID != value.ProcessID {
		return fmt.Errorf("%w: invalid process event identity", ErrProtocol)
	}
	*e = ProcessEvent(value)
	e.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (e ProcessEvent) MarshalJSON() ([]byte, error) {
	if len(e.raw) == 0 {
		return nil, fmt.Errorf("%w: missing original process event", ErrProtocol)
	}
	return e.raw, nil
}
