package admission

import (
	"errors"
	"time"
)

var (
	ErrClosed    = errors.New("admission pool closed")
	ErrQueueFull = errors.New("admission queue full")
)

type Limits struct {
	Total             int `json:"total"`
	PerWorkspace      int `json:"per_workspace"`
	QueueTotal        int `json:"queue_total"`
	QueuePerWorkspace int `json:"queue_per_workspace"`
}

type Owner struct {
	Workspace    string `json:"workspace"`
	RunID        string `json:"run_id"`
	RequestID    string `json:"request_id"`
	Interactive  bool   `json:"interactive"`
	ExclusiveKey string `json:"-"`
}

type Entry struct {
	Owner
	SlotID    uint64     `json:"slot_id"`
	QueuedAt  time.Time  `json:"queued_at"`
	GrantedAt *time.Time `json:"granted_at"`
	Reason    string     `json:"reason"`
}

type Event struct {
	Sequence         uint64    `json:"sequence"`
	State            string    `json:"state"`
	Entry            Entry     `json:"entry"`
	At               time.Time `json:"at"`
	WaitMilliseconds int64     `json:"wait_milliseconds"`
}

type Snapshot struct {
	ObservedAt time.Time `json:"observed_at"`
	Limits     Limits    `json:"limits"`
	Active     []Entry   `json:"active"`
	Waiting    []Entry   `json:"waiting"`
	Recent     []Event   `json:"recent"`
}
