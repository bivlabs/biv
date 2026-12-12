package protocol

import (
	"encoding/json"
	"fmt"
	"time"
)

type State string

const (
	Running     State = "running"
	Completed   State = "completed"
	Failed      State = "failed"
	Cancelled   State = "cancelled"
	Interrupted State = "interrupted"
)

type Run struct {
	ID            string      `json:"id"`
	State         State       `json:"state"`
	Sequence      uint64      `json:"sequence"`
	Error         string      `json:"error,omitempty"`
	Failure       *RunFailure `json:"failure,omitempty"`
	ExecutionPath *string     `json:"execution_path,omitempty"`
	raw           json.RawMessage
}

type RunFailure struct {
	Category     string     `json:"category"`
	Action       string     `json:"action,omitempty"`
	Turn         int        `json:"turn,omitempty"`
	Attempt      int        `json:"attempt,omitempty"`
	Status       int        `json:"http_status,omitempty"`
	Effects      RunEffects `json:"effects"`
	RetrySafe    bool       `json:"retry_safe"`
	Transient    bool       `json:"transient"`
	Limit        *RunLimit  `json:"limit,omitempty"`
	RetryAfterMS int64      `json:"retry_after_ms,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	ResetAt      *time.Time `json:"reset_at,omitempty"`
}

type RunEffects struct {
	Writes   int `json:"writes"`
	Commands int `json:"commands"`
	Tasks    int `json:"tasks"`
}

type RunLimit struct {
	Name  string `json:"name"`
	Value int64  `json:"value"`
}

func (r *Run) UnmarshalJSON(data []byte) error {
	type fields Run
	var decoded fields
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fmt.Errorf("%w: run: %w", ErrProtocol, err)
	}
	if !safeID.MatchString(decoded.ID) {
		return fmt.Errorf("%w: missing or invalid run ID", ErrProtocol)
	}
	switch decoded.State {
	case Running, Completed, Failed, Cancelled, Interrupted:
	default:
		return &UnknownRunStateError{decoded.State}
	}
	if f := decoded.Failure; f != nil && (f.Category == "" || f.Turn < 0 || f.Attempt < 0 || f.RetryAfterMS < 0 ||
		f.Effects.Writes < 0 || f.Effects.Commands < 0 || f.Effects.Tasks < 0 || f.Limit != nil && f.Limit.Name == "") {
		return fmt.Errorf("%w: invalid run failure", ErrProtocol)
	}
	if validateExecutionPath(decoded.ExecutionPath) != nil {
		return fmt.Errorf("%w: invalid run execution path", ErrProtocol)
	}
	*r = Run(decoded)
	r.raw = append(json.RawMessage(nil), data...)
	return nil
}

type UnknownRunStateError struct{ State State }

func (e *UnknownRunStateError) Error() string {
	return fmt.Sprintf("%s: unknown run state %q", ErrProtocol, e.State)
}
func (e *UnknownRunStateError) Unwrap() error { return ErrProtocol }

func (r Run) MarshalJSON() ([]byte, error) {
	if len(r.raw) == 0 {
		return nil, fmt.Errorf("%w: missing run receipt", ErrProtocol)
	}
	return r.raw, nil
}

type Event struct {
	Sequence uint64 `json:"sequence"`
	RunID    string `json:"run_id"`
	Kind     string `json:"kind"`
	raw      json.RawMessage
}

func (e *Event) UnmarshalJSON(data []byte) error {
	type fields Event
	var decoded fields
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fmt.Errorf("%w: event: %w", ErrProtocol, err)
	}
	if decoded.Sequence == 0 || !safeID.MatchString(decoded.RunID) || decoded.Kind == "" {
		return fmt.Errorf("%w: missing event identity or sequence", ErrProtocol)
	}
	*e = Event(decoded)
	e.raw = append(json.RawMessage(nil), data...)
	return nil
}

func (e Event) MarshalJSON() ([]byte, error) {
	if len(e.raw) == 0 {
		return nil, fmt.Errorf("%w: missing event payload", ErrProtocol)
	}
	return e.raw, nil
}
