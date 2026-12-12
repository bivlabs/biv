# Resource admission

This standard-library-only package is independent of its parent `core` package.
Each resource manager owns one pool. Model calls retain their separate scheduler.

```go
type Limits struct {
    Total, PerWorkspace, QueueTotal, QueuePerWorkspace int
}
type Owner struct {
    Workspace, RunID, RequestID string
    Interactive bool
    ExclusiveKey string // internal equality key; excluded from JSON
}
type Entry struct {
    Owner
    SlotID uint64
    QueuedAt time.Time
    GrantedAt *time.Time
    Reason string
}
type Event struct {
    Sequence uint64
    State string // queued, acquired, released, cancelled
    Entry Entry
    At time.Time
    WaitMilliseconds int64
}
type Snapshot struct {
    ObservedAt time.Time
    Limits Limits
    Active, Waiting []Entry
    Recent []Event
}
func New(limits Limits) *Pool
func (*Pool) Acquire(ctx context.Context, owner Owner) (func(), error)
func (*Pool) Snapshot(workspace string) (Snapshot, <-chan struct{})
func (*Pool) Close()
func (*Pool) Drain(ctx context.Context) error
var ErrClosed, ErrQueueFull error
```

All public snapshot fields use snake_case JSON names. Empty workspace identifies
one unscoped caller bucket; an empty Snapshot filter observes all buckets.
ExclusiveKey never appears in JSON. No command, URL or credential is recorded.
Recent retains at most 256 events for this process lifetime. Workspace-filtered
snapshots contain only that workspace's entries and events, without global counts.
Snapshot is a pure read and its change channel closes on the next state change.

Limits are trusted constructor settings: positive total and per-workspace caps,
per-workspace no larger than total, nonnegative queue caps, and per-workspace
queue cap no larger than total queue cap. Invalid settings panic. Zero queue
capacity preserves a caller's immediate-capacity-error contract.

Acquire first checks cancellation and closure. It grants eligible waiting
workspaces in round-robin order. Within a workspace, interactive work may pass
background work at most three grants while eligible background work is waiting.
An occupied ExclusiveKey blocks that entry without blocking other eligible work.
Queue capacities bound pending admissions, not active entries. Wait reasons are
`global_limit`, `workspace_limit` or `profile_busy`.

A cancelled queued or unreturned grant is removed and releases capacity. Once
Acquire returns a release function, only its owner releases it, after actual
resource cleanup. Release is idempotent. Close rejects new admissions and wakes
queued calls without revoking handed-off leases. Drain joins all remaining
leases; managers use Close followed by child cleanup and Drain.

Manager integrations:

- Processes retain `New(ctx, directory)` with legacy 64/64 immediate admission.
  `NewWithAdmission(ctx, directory, pool)` owns the supplied pool.
  `StartGuarded(ctx, owner, request, guard func() (func(), error))` is the guarded
  production entry; Start delegates with nil guard. After admission, call guard
  outside the process manager mutex, then hold its returned unlock through the
  short acceptance and launch. Core-to-manager lock order is preserved. Dedup
  accepted and pending `(RunID, RequestID)` requests before queueing.
- LSP retains `New(ctx)` with legacy 8/8 immediate admission.
  `NewWithAdmission(ctx, pool)` owns the supplied pool. Dedup RequestID before
  queueing. After registration, initialization uses a manager-owned bounded
  context; disconnect only ends the caller's wait. A queued creator's cancellation
  cancels creation; a duplicate observer's cancellation does not.
- Browser `New(root)` uses 2/1, queue 64/16.
  `NewWithAdmission(ctx, root, pool)` owns the supplied pool. Request and
  HTMLRequest carry trusted Workspace, RunID and RequestID fields populated by
  core, plus their existing Interactive flag. Named profiles use their owned
  directory as ExclusiveKey and retain the nonblocking filesystem lock.
  `Close() error` cancels owned browser calls and joins cleanup.
- All managers expose `Scheduling(workspace) (admission.Snapshot, <-chan struct{})`.

Core supplies independent pools: processes 64/16, LSP 8/2, browser 2/1, each with
queue 64/16. These are conservative host safety caps, not throughput promises.
No running resource is evicted to make room. Process and LSP accepted lifetimes
belong to their manager; browser reads remain bounded request operations.
