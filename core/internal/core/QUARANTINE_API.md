# Journal quarantine and lifecycle boundaries

T08 keeps a damaged run/process file at its original path, closed and unchanged,
until the owner releases it (see Owner release).
It does not create a replacement journal or manufacture a Run/Process from a
valid prefix. Complete corruption and an uncommitted final tail are distinct;
the latter retains the existing truncation contract only for otherwise valid
journals. File identity/admission checks precede that truncation.

## Classification and ownership

Shared `recordlog.Problem` and `recordlog.Corruption` declarations are in
`recordlog/corruption.go`. A constructor isolates only a directly returned
`*recordlog.Corruption`. Load wrappers return that exact type only after the
rejected file closes successfully. A joined close error or other infrastructure
error remains fatal. Do not catch arbitrary ErrInvalid or all open failures.

Codes distinguish `invalid_json`, `sequence_gap`, `identity_mismatch` and
`admission_missing`. No malformed payload or parser excerpt enters diagnostics.
Only a valid committed admission identity may set Attributed, Workspace,
RequestID, OwnerRunID or SessionID. Conflicting or missing identity remains
unattributed. Empty new journals and complete records without admission are not
the same thing; the latter must never enter empty-file deletion.

Core and processes alias `ErrQuarantined` to `recordlog.ErrQuarantined`.
Quarantined IDs and known request/start keys remain reserved separately from
usable records. Original access or retry fails explicitly; absence from the
usable map does not establish that work was never admitted.

## Isolation granularity

An attributed problem places its affected workspace on an execution hold.
This deliberately uses the existing project boundary: task/fork/source/review
execution already pins the workspace. Valid records remain readable as original
evidence, but new execution and automatic orchestration in that workspace stop.
An unattributed problem imposes a service-wide new-execution hold because request
uniqueness and ownership cannot be proven. Existing proven receipts and intact
read-only project opening remain available.

Collect all run/process problems before reconciliation or worker startup.
Do not reconstruct or view graphs with unavailable nodes. Known quarantine
dependencies hold their workspace; unexplained structural inconsistencies remain
fatal. Intact queues/goals in held workspaces do not reconcile missing admissions
as unsubmitted work, retry frozen operations, dispatch or claim completion.
Do not refund reservations or synthesize terminal outcomes.

Corruption in goal/queue journals themselves remains a specifically identified
orchestration-metadata startup failure. Their files are scoped; this is a
deliberate limit of the run/process isolation guarantee, not a claim that they
are inherently global data. Shared authority/auth/memory/intent metadata remains
fail-closed with component-specific startup errors.

## Integration APIs and edit ownership

```go
// Parent-owned Engine field:
// recovery recoveryState

// Core recovery implementation owns these declarations:
type recoveryState struct { /* issues, reserved identities and project holds */ }
func (e *Engine) noteProblem(recordlog.Problem)
func (e *Engine) checkWorkspaceAvailableLocked(workspace string) error
func (e *Engine) quarantinedRunLocked(id RunID) bool
func (e *Engine) quarantinedRequestLocked(id string) bool
func (e *Engine) Recovery() []recordlog.Problem
// Parent-owned bridge for direct server manager admissions:
func (e *Engine) CheckExecutionWorkspace(workspace string) error

// Process integration owns:
func (m *processes.Manager) Problems() []recordlog.Problem
```

The parent owns core run-loader classification, engine constructor ordering,
server/CLI diagnostics and lifecycle checks. Core recovery owns admission and
dependency guards, graph/queue/goal recovery, and its compact recoveryState.
Process recovery owns its loader, reserved starts, unavailable-ID lookups and
Problems. All returned diagnostic slices are detached and stably sorted.

Before invoking graph/queue/goal recovery, the parent calls noteProblem for every
run problem and every Processes.Problems entry. Helpers operate under the engine
lock after publication; constructor use is single-threaded before publication.
A control action never bypasses a recovered startup hold; only an owner release
lifts one (see Owner release).
Server LSP startup checks this immutable recovery hold before manager admission.
This is not a mutable idle-count preflight or a maintenance-stop guarantee.

## HTTP and explicit operator actions

Existing run/process list arrays contain only usable records. One new
operator-only `GET /v1/recovery` exposes `{"problems":[...],"released":[...]}`. Normal authorization
still requires fully established resource ownership; do not weaken memory/goal
restrictions to expose quarantine prefixes. Authorized direct quarantine errors
map to HTTP 503 with `code:"journal_quarantined"` and the existing error shape.
The CLI's read-only `recovery` command prints this operator report.

`prepare/start` never replace a serving instance, including incompatible ones.
Explicit operator `stop` retains its documented cancellation behavior.
Rollback selects an explicitly retained verified executable after deliberate
shutdown; it is not a newly introduced automatic updater or installer.

A complete atomic idle-only maintenance stop would require new quiescence and
admission APIs in authflow/access/LSP, outside this increment's scope. Do not
implement a racy status-count preflight or advertise such a guarantee. Preserve
and test non-replacement instead. Installed/default-engine switching and real
accounts remain separately gated later in the approved plan.

## Owner release

`runtime.recovery-release.v1` lets the owner set a record with a proven
workspace aside ([core contract](../../docs/core-contract.md#owner-release-of-a-damaged-record)).
`recovery_release.go` owns `recovery/releases.jsonl`, opened before the process
manager and the run scan. A release is journaled and synced before its file is
renamed to `recovery/preserved/<runs|processes>/<id>.jsonl`. Released IDs stay
reserved without a hold (`reserveReleased`, and the `released` problems passed
to `processes.NewWithAdmission`); a file back under a released ID is never
loaded. Registry damage beyond a torn last line stays fatal; a missing or
reappearing file is reported, not fatal.

While held, goal `stop` (authorized through `GoalForControl`) and queue
`abandon` are the owner's only actions, each ending work that depends on the
record. After a release, recovery treats the ID as a known unavailable run: a
queue whose session holds it gets a problem, a graph naming it is not loaded,
and goal recovery leaves an operation on it as recorded. A session holding it
refuses new work with `session_damaged` (`damagedSessionLocked`).
