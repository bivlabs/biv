package scheduling

import (
	"errors"
	"fmt"
	"time"

	"github.com/bivlabs/biv/core/internal/core/admission"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/runstate"
)

type ModelConcurrency struct {
	Total        int `json:"total"`
	PerWorkspace int `json:"per_workspace"`
	PerAuthRoute int `json:"per_auth_route"`
}

type ModelCall struct {
	RunID     runstate.RunID    `json:"run_id,omitempty"`
	Workspace string            `json:"workspace"`
	Provider  provider.Name     `json:"provider"`
	Auth      provider.AuthMode `json:"auth"`
	BindingID string            `json:"binding_id,omitempty"`
	Purpose   string            `json:"purpose"`
}

type ModelWait struct {
	State        string     `json:"state"`
	Reason       string     `json:"reason,omitempty"`
	Purpose      string     `json:"purpose"`
	Milliseconds int64      `json:"milliseconds,omitempty"`
	RetryAt      *time.Time `json:"retry_at,omitempty"`
}

type ScheduledModelCall struct {
	ModelCall
	SlotID   uint64     `json:"slot_id"`
	QueuedAt time.Time  `json:"queued_at"`
	Reason   string     `json:"reason,omitempty"`
	RetryAt  *time.Time `json:"retry_at,omitempty"`
}

type ModelSchedulerSnapshot struct {
	ObservedAt time.Time                     `json:"observed_at"`
	Limits     ModelConcurrency              `json:"limits"`
	Active     []ScheduledModelCall          `json:"active"`
	Waiting    []ScheduledModelCall          `json:"waiting"`
	Resources  map[string]admission.Snapshot `json:"resources"`
}

var ErrModelQueueFull = errors.New("model call queue is full")

func (limits ModelConcurrency) normalized() (ModelConcurrency, error) {
	if limits.Total < 0 || limits.Total > 128 ||
		limits.PerWorkspace < 0 || limits.PerWorkspace > 128 ||
		limits.PerAuthRoute < 0 || limits.PerAuthRoute > 128 {
		return ModelConcurrency{}, fmt.Errorf("%w: model concurrency must be between 0 and 128", runstate.ErrInvalid)
	}
	if limits.Total == 0 {
		limits.Total = 8
	}
	if limits.PerWorkspace > limits.Total || limits.PerAuthRoute > limits.Total {
		return ModelConcurrency{}, fmt.Errorf("%w: model per-flow concurrency exceeds total", runstate.ErrInvalid)
	}
	if limits.PerWorkspace == 0 {
		limits.PerWorkspace = min(2, limits.Total)
	}
	if limits.PerAuthRoute == 0 {
		limits.PerAuthRoute = min(4, limits.Total)
	}
	return limits, nil
}

type modelRoute struct {
	provider provider.Name
	auth     provider.AuthMode
	binding  string
}

func (call ModelCall) route() modelRoute {
	return modelRoute{call.Provider, call.Auth, call.BindingID}
}
