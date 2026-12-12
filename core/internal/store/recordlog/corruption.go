package recordlog

import (
	"errors"
	"fmt"
)

var ErrQuarantined = errors.New("journal quarantined; operator recovery inspection required")

type Problem struct {
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	File       string `json:"file"`
	Sequence   uint64 `json:"sequence"`
	Code       string `json:"code"`
	Attributed bool   `json:"attributed"`
	Workspace  string `json:"workspace,omitempty"`
	RequestID  string `json:"request_id,omitempty"`
	OwnerRunID string `json:"owner_run_id,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
}

type Corruption struct {
	Problem Problem
	Cause   error `json:"-"`
}

func (e *Corruption) Error() string {
	return fmt.Sprintf("%s journal has committed corruption at sequence %d (%s)",
		e.Problem.Kind, e.Problem.Sequence, e.Problem.Code)
}

func (e *Corruption) Unwrap() error { return e.Cause }
