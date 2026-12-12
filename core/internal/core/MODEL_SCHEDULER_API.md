# Model scheduler API

The scheduler in `internal/agent/scheduling` is an application safety boundary.
Its concurrency limits are not estimates of provider quotas. Callers validate
routes before acquisition and start budget accounting and one provider operation
only after successful acquisition. They release immediately after that operation,
including errors, before refresh, cooldown, tools, or child waits.

```go
type ModelConcurrency struct {
    Total        int `json:"total"`
    PerWorkspace int `json:"per_workspace"`
    PerAuthRoute int `json:"per_auth_route"`
}

type ModelCall struct {
    RunID     runstate.RunID    `json:"run_id,omitempty"`
    Workspace string           `json:"workspace"`
    Provider  provider.Name    `json:"provider"`
    Auth      provider.AuthMode `json:"auth"`
    BindingID string           `json:"binding_id,omitempty"`
    Purpose   string           `json:"purpose"`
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

func New(context.Context, ModelConcurrency, func() time.Time) (*Scheduler, error)
func (*Scheduler) Acquire(context.Context, ModelCall, func(ModelWait) error) (func(), error)
func (*Scheduler) DeferRoute(ModelCall, time.Duration)
func (*Scheduler) Snapshot(string) ModelSchedulerSnapshot
```

The engine passes its root context and `time.Now` at construction.
`internal/core/model_admission.go` records wait events and adds the resource
snapshots after reading the model queues. `internal/runstate` defines the
shared `RunID`, `ErrInvalid` and `ErrClosed`; the queue-full error belongs to
the scheduler. The engine retains its existing names for these types and errors.

Zero limits default to total 8, workspace min(2, total), and auth route
min(4, total). Negative values, values above 128, and explicit per limits
above the effective total wrap `ErrInvalid`. Queue overflow returns
`ErrModelQueueFull`: at most 256 pending calls globally and 64 per workspace.
A directly runnable call is admitted even when unrelated blocked queues are full.

The auth route key is exactly `(Provider, Auth, BindingID)` and is shared across
workspaces. Empty workspace is a valid, distinct scheduling flow. Nonempty
snapshot workspace filters by exact equality; empty snapshot workspace returns
all flows for the operator. Snapshots contain metadata only, with detached
slices and timestamps and no global counts outside the selected workspace.

Queued acquisition calls its callback synchronously with `waiting`, then
`admitted` after reservation, or `cancelled` on failure. The callback is optional.
An immediate acquisition makes no callback. Callbacks for one acquisition never
overlap, and no callback runs under the scheduler mutex. `waiting` captures the
initial blocking reason and optional cooldown deadline; terminal events include
elapsed queue time. Reasons are `global_limit`, `workspace_limit`,
`auth_route_limit`, and `provider_backoff`; cooldown takes precedence so its
deadline remains visible even when another limit also blocks the request.

A callback error removes the queued request or releases its reservation and
returns that error. The scheduler attempts `cancelled` after any failed queued
acquisition, including a failed `waiting` or `admitted` callback; errors from
that final notification are joined with the original error. A successful
`admitted` callback can still be followed by `cancelled` if cancellation arrives
before acquisition returns. Callbacks must finish promptly and honor the
caller's context when performing I/O. Cancellation removes the scheduler entry
even while a callback is running; the synchronous acquisition cannot return
until that callback returns.

Caller cancellation and deadlines return their context errors; scheduler root
shutdown returns `ErrClosed`. Both are checked again after grant and after the
admitted callback. The successful acquisition is the handoff of the reservation
to the caller, which must use its idempotent release function even if its
context is subsequently cancelled. Shutdown clears all scheduler metadata and
admits no further calls.

Pending workspace queues rotate after every grant. Each visit selects the
oldest eligible call, bypassing blocked routes while preserving same-route
FIFO. Capacity reservations and all queue transitions occur under one mutex;
notification happens after unlock. A single timer wakes the earliest route
cooldown. Positive defer delays extend an exact-route cooldown, never shorten
it; zero or negative delays do nothing. Expired cooldowns and empty queues are
removed. There is no priority, provider fallback, polling loop, virtual finish
time, or shuffle sharding.
