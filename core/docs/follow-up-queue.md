# Explicit follow-up queue

Each queue belongs to one existing workspace/session. The operator explicitly
adds complete next-run requests, including route, images, reasoning, application
instructions and grants. Queue entries are separate from safe-boundary steer
instructions. No model tool can add follow-up work.

Admission durably records the entry before acknowledging it. Waiting entries
have no executing run or deadline. A dispatcher records an admission intent,
then uses the existing run-submission boundary with the entry's frozen request
ID. A restart resolves that ID against run journals before doing anything else:
an already admitted run is never executed again; interrupted/cancelled/failed
work pauses the queue. Only work that was durably queued but not admitted can
be submitted after recovery.

Only the normal completion of the predecessor permits automatic advancement.
A running task, its required question/approval, and live descendants keep the
next entry waiting. Failure/cancellation/interruption pauses automatic progress.
Resume is explicit and bound to the current session head. Direct activity that
changes that head outside the queue also requires an explicit resume.

Pause or withdrawal never claims to cancel an already admitted run. Cancellation
remains the exact run operation. Cancelling the current top-level session head
durably pauses its existing queue under the core admission lock before
cancelling the run. A late stop never targets a newer head; child cancellation
does not pause the parent queue. An entry already in admission may still
finish admission. Closing an observer does neither.

A session recall (POST `/v1/sessions/interrupt` or `/v1/sessions/dequeue`)
withdraws every waiting entry, each with its own receipt, and hands the texts
back with the session's unapplied instructions ([runtime control](runtime-control.md)).
An owner quit (POST `/v1/workspaces/quit`) pauses every unpaused queue in the
workspace with the reason `owner quit`; entries stay ([core contract](core-contract.md#owner-quit)).

Mutations use an expected queue revision and an idempotency ID. Pending entries
can be edited, withdrawn or moved; admission freezes them. Original mutation
receipts/events remain readable, including unknown fields. A lost reply is
retried with exactly the same body; stale edits cannot silently overwrite a
different client's changes.

The core owns storage, scheduling and effect permission enforcement. Biv owns
Alt+Enter, the queue editor, confirmation/grant UI and next-run builder policy.
Queue notifications use committed journal events and channels, not polling
sleeps. Both products remain independently buildable.

## Implemented core and wire boundary

The core now exposes GET/POST `/v1/queues` and GET `/v1/queues/events`.
GET and event queries require `workspace` and `session_id`; events also accept
`after`. POST accepts a `QueueChange` with `request_id`, `expected_revision`,
and action `add`, `edit`, `withdraw`, `move`, `pause`, `resume` or `abandon`.
Add/edit carry a complete run `request`; move uses `before_id` (empty means
last); add/resume bind `after_run_id` to the current session head.
`abandon` (`runtime.recovery-release.v1`) carries `item_id` and ends an entry
admitted as a run that is now a damaged record. Only the owner-scope client
sends it, and it is the one queue change that works while that record holds the
workspace. The entry ends `abandoned` and the queue stays paused until resumed
([owner release](core-contract.md#owner-release-of-a-damaged-record)).

Waiting requests are limited to the existing session's model route.
At most 32 unsettled entries and 4 MiB of serialized request data are retained
as active work. The queue journal is bounded to 64 MiB; mutation admission
reserves room for execution receipts. Snapshots show active work plus the last
16 settled entries; the original event stream retains the history.

States distinguish `waiting`, `submitting`, `admitted`, `running`, terminal
run outcomes, `withdrawn` and `abandoned`. `admitted` has a durable run ID; `running`
requires an observed `model_request` event. Pause affects waiting entries,
not an admission already in flight.

Optional `draft_revision` on add binds the request to that exact saved
workspace/session draft, including images. The core rejects mismatches before
admission. `consumed_draft_revision` is the highest proven consumed revision
in the snapshot. This lets a client recover from a lost enqueue reply without
restoring the already-queued input as a fresh draft. It must only clear an
unchanged draft restored from that exact revision; a newly edited draft stays.
Duplicate mutation lookup precedes revalidation of the now-changed draft.

Biv headless commands are `queue get`, `queue events`, and
`queue change --json JSON` / `--stdin`. The latter supplies Biv's application
instructions for add/edit. Original receipts and event cursors are preserved.
The TUI offers Alt+Enter and `/queue`: add, multiline prompt editing, withdrawal,
ordering, pause/resume and recorded-run navigation. Pending entries retain
their settings and grants. Queue state and event cursors come from the core;
the client does not start queued runs. Selection follows an entry's stable ID
through reordering, and a vanished selection must be explicitly replaced.

The core tests have verified frozen images/reasoning, no steer contamination,
single execution, required-question waiting, editing/reordering/withdrawal,
failure-gated resume, and a crash gap between run admission and its queue
receipt. Recovery found the existing cancelled run instead of reexecuting it.
Unknown receipt fields and consumed-draft revision evidence survived replay.
