package processes

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

var (
	ErrInvalid     = errors.New("invalid process request")
	ErrNotFound    = errors.New("process not found")
	ErrConflict    = errors.New("process request conflicts with recorded state")
	ErrClosed      = errors.New("process manager is closed")
	ErrQuarantined = recordlog.ErrQuarantined
)

type State string

const (
	Running     State = "running"
	Completed   State = "completed"
	Failed      State = "failed"
	Cancelled   State = "cancelled"
	Interrupted State = "interrupted"
)

type Owner struct {
	RunID         string  `json:"run_id"`
	SessionID     string  `json:"session_id"`
	Workspace     string  `json:"workspace"`
	ExecutionPath *string `json:"execution_path,omitempty"`
}

type Start struct {
	RequestID string   `json:"request_id"`
	Argv      []string `json:"argv"`
	Timeout   int      `json:"timeout_seconds"`
	PTY       bool     `json:"pty,omitempty"`
	Cols      int      `json:"cols,omitempty"`
	Rows      int      `json:"rows,omitempty"`
	Keep      bool     `json:"keep,omitempty"`
	Label     string   `json:"label,omitempty"`
}

type Record struct {
	ExecutionPath *string   `json:"execution_path,omitempty"`
	ID            string    `json:"id"`
	Owner         Owner     `json:"owner"`
	Request       Start     `json:"request"`
	State         State     `json:"state"`
	PID           int       `json:"pid,omitempty"`
	ExitCode      *int      `json:"exit_code"`
	Error         string    `json:"error,omitempty"`
	DroppedBytes  int64     `json:"dropped_bytes"`
	Sequence      uint64    `json:"sequence"`
	CreatedAt     time.Time `json:"created_at"`
	Cols          int       `json:"cols,omitempty"`
	Rows          int       `json:"rows,omitempty"`
}

type Input struct {
	RequestID string `json:"request_id"`
	Data      []byte `json:"data,omitempty"`
	EOF       bool   `json:"eof,omitempty"`
}

type Receipt struct {
	ProcessID string `json:"process_id"`
	RequestID string `json:"request_id"`
	Sequence  uint64 `json:"sequence"`
}

type Resize struct {
	RequestID string `json:"request_id"`
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
}

type Event struct {
	Sequence  uint64         `json:"sequence"`
	ProcessID string         `json:"process_id"`
	Time      time.Time      `json:"time"`
	Kind      string         `json:"kind"`
	Process   *Record        `json:"process,omitempty"`
	Stream    string         `json:"stream,omitempty"`
	Data      []byte         `json:"data,omitempty"`
	Input     *Input         `json:"input,omitempty"`
	Resize    *Resize        `json:"resize,omitempty"`
	Secret    *SecretReceipt `json:"secret,omitempty"`
	Error     string         `json:"error,omitempty"`
	raw       json.RawMessage
}

func (e *Event) UnmarshalJSON(data []byte) error {
	type wire Event
	var value wire
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*e = Event(value)
	e.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (e Event) MarshalJSON() ([]byte, error) {
	if len(e.raw) != 0 {
		return e.raw, nil
	}
	type wire Event
	return json.Marshal(wire(e))
}

type View struct {
	Process Record  `json:"process"`
	Events  []Event `json:"events"`
}
