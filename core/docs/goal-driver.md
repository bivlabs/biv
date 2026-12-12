# Durable goal driver

The Biv Core driver, version-1 HTTP endpoints and pinned policy registration
are implemented. Real subprocess/core fixtures cover dispatch,
pause/stop/resume, crash recovery, aggregate model attempts, review and
acceptance.

## Ownership

Biv Core owns the goal journal, dispatch, execution, resource reservations,
action holds and restart recovery. A hash-pinned, short-lived application
command supplies one next decision at a time. For the builder this command is
`biv goal-step`. It reads original core receipts and returns JSON; it does
not start models, execute workspace tools, maintain a journal or run a daemon.

The runtime does not parse Biv plan/comparison fences or contain its
interview policy. It validates the proposed operation against the goal's
immutable scope, route, grant ceiling, current control state and budgets.
Biv retains its existing plan, comparison and acceptance preparation code.

The policy executable is installed explicitly into private, content-addressed
runtime storage. A goal pins its digest. The driver verifies it before
invocation, provides bounded input, limits time/output and records the complete
decision. A missing or changed artifact holds the goal; an update does not
silently replace an active goal's policy.

## Goal data and public boundary

The version-1 goal admission records:

- Caller-generated request ID and runtime-generated goal ID; original intent reference and
  complete receipt; declared caller and workspace.
- An explicit provider/auth/model route and run defaults.
- Maximum write/exec/memory grants, effect policy and command authorizations.
- Exact policy artifact digest and opaque application checkpoint.
- Absolute deadline, maximum submitted runs, provider attempts and repairs.
- Funding route and any exact-goal local operator assignment receipt.

Runtime states are `active`, `held`, `paused`, `complete`, `stopped` and
`incomplete`. Opening Plan, agreement, Work, review and comparison are
application checkpoint values, not engine state enums.

The endpoints are `POST /v1/goals`, `GET /v1/goals`,
`GET /v1/goals/{id}`, `GET /v1/goals/{id}/events?after=N` (NDJSON), and
`POST /v1/goals/{id}/controls`. A creation body is `GoalSpec`; a control body is
`GoalChange` in `internal/core/goal_types.go`. Creation returns the original
admission event even on an identical retry. New goals are paused; an API-key
goal is held until a separate `assign` control and explicit `resume`.

`GET /v1/goals/{id}/activity` adds bounded owned-run references, original final
reply references and currently pending question/approval references. Every
reference has a run/event cursor and hash; action digests remain separate from
event hashes. Terminal runs do not keep expired decisions in the pending list.
This is a read, never a decision or a new execution.
Successful `finish` results retain `{run_id, acceptance_sequence,
comparison_run_id}` so a reader can recover the original acceptance after the
pending operation is cleared.

Controls use `expected_control_revision`, separate from the event `sequence`.
Model attempts and other progress do not invalidate a current stop command.
Pause, stop, resume, re-pin and budget/assignment changes carry
idempotency IDs. Pause and stop first commit the control, closing the goal to
new runs and workspace effects. They then request cancellation of the goal's
policy decision, all its live runs (including read-only primaries and children),
and their processes, including kept processes. Other goals and ordinary work
in the same workspace are not cancelled. The control receipt acknowledges the
request; terminal run and process receipts show when the work actually ended.
An effect admitted before the control may already have taken effect: cancellation
does not roll it back. Only an explicit resume can restart the policy; neither
a restart nor a resume replays admitted effects or resets spent budgets.
An owner quit (POST `/v1/workspaces/quit`) pauses every active goal in the
workspace with the reason `owner quit` ([core contract](core-contract.md#owner-quit)).
While a damaged record holds the goal's workspace (`runtime.recovery-release.v1`),
stop is the one control that still works: it ends a goal that depends on the
record so the owner can release it
([owner release](core-contract.md#owner-release-of-a-damaged-record)). Reading
the goal and every other control stay refused until the hold lifts.

With `runtime.goal-notes.v1` the action `note` records what the owner wrote
while the goal runs: its `reason` (1..4096 bytes of text) is appended to the
goal's `notes` as `{control_revision, text, time}`, at most 64 per goal, and
the state does not change. A stopped goal takes no note. The engine does not
interpret notes or interrupt the current operation; the policy reads them at
its next decision and decides what they mean. A re-pin starts the policy over,
so it also clears `notes`; the journal keeps every note control.

Every response/event retains its original JSON and cursor, including unknown
native event members. Malformed policy output is retained in its invocation
receipt and holds the goal. Invalid public control requests return an error
without becoming an admitted control.

Install a built executable with `biv-core --data-dir DIR policy install PATH`;
`policy list` lists verified artifacts. Goal policy selection contains the
returned `sha256` and arguments such as `["goal-step"]`. This does not start
the executable. Dispatch starts only through the serving private Unix core and
an active goal. Install/select operations never switch an existing goal's pin.

## One decision, one operation

A policy result echoes the input goal event sequence and artifact digest and returns an
application checkpoint, decision/evidence references and exactly one operation:
submit a run, have the engine run the agreed checks, define an intake intent,
create a review, accept, reflect, remember, hold or finish.
The policy command has no approval-decision operation.

Before execution, the driver commits the complete frozen operation, a
deterministic operation/request ID and its resource reservation. Run admission
then validates that reservation under the engine admission lock. Runs and
delegated children carry goal/operation lineage.

Run, review and acceptance operations must be reconcilable by their frozen
operation IDs. After restart, an existing receipt is adopted; an admitted
execution is never replayed. Interrupted work with uncertain effects holds
for reconciliation. With `runtime.goal-readonly-restart.v1`, an interrupted run that
could not change anything (no write, exec or memory-write grant, and no
interrupted run under it with one) is not uncertain: the policy reads its
receipt and decides, so a goal's read-only lead goes on after a restart. Only the read-only policy invocation can be repeated
without another execution admission.

Pause prevents subsequent admissions while already admitted work remains
visible. Stop closes the admission gate durably before cancelling owned work.
Client disconnect has neither effect.

An interrupted run produces `uncertain_run`. Resume requires that exact
`reconciled_run` plus an operator reason. It consumes the interrupted receipt,
not a replayed run. Re-pin is allowed only while inactive with no live owned
runs; it resets the application checkpoint, pending operation and last result,
retains spent budgets, and does not erase an unresolved interrupted run.
An admitted run's context deadline is the earlier of its run/parent deadline
and the goal deadline. Changing the goal deadline waits for admitted runs to
end; it does not extend a live provider call implicitly.

## Inspecting interrupted local effects

`runtime.goal-recovery-review.v1` adds
`POST /v1/goals/{id}/recovery-review` with
`{request_id,expected_control_revision,uncertain_run}`. The engine resolves the
original frozen operation and run; callers supply no paths, hashes, commands or
verdicts. HTTP 201 returns an immutable version-1 receipt with `review_id`
(the goal-scoped request ID), `goal_id`, journal `sequence`, `control_revision`,
`uncertain_run`, `operation_id`, optional content-free `target`, non-null
`confirmed` and `unconfirmed` arrays, and `allowed_actions`.

The actions are `["defer"]` or `["defer","resume"]`. They describe the
observation, not permission or acceptance. Inspection and identical replay
invoke no model, tool, policy executable or command. They remain available
without model/run budget. Assignment, deadline and next-decision restrictions
appear as operational `unconfirmed.kind` values:
`recovery_assignment_required`, `recovery_deadline_exceeded`,
`recovery_decision_budget_exhausted`. Other limitations describe unknown effects
or incomplete evidence. A command exit code does not prove its external outcome.

A resume uses the existing controls endpoint and additionally supplies
`recovery_review_id`, the exact `reconciled_run` and an operator reason.
Omission alone retains the explicit legacy manual control; null/empty references
and references on other actions are invalid. Clients never discard a refused
reference and retry the manual path automatically.

The new control reauthorizes all sources, verifies the creating engine
incarnation and exact original admission, then reobserves the bounded files and
the identity of the same opened root under the control lock. One durable control
preserves the interrupted result and spent usage, clears the pending operation
and uncertain run, and keeps any prior blocked-admission stop outcome. It never
resubmits the old operation or turns interruption into success.

After an engine restart a new observation needs a new review ID. Historical
review replay remains identical, and an identical already committed control
still replays before freshness checks, after authorization. New committed
reviews supersede earlier ones. Detected mismatches are durably invalidated;
restoring bytes does not revive a retired review. If the invalidation cannot be
stored, the request fails and the live consumption binding is still retired.
Restart also expires that binding; a storage failure never acknowledges success.

Positive v1 cases require complete local-file start/finish evidence and current
matching targets. New writable runs record these narrow file receipts alongside
any command observation. Older runs without them remain unconfirmed. Unknown,
hosted or external effects, missing children, incomplete journals, and writes
whose ordering cannot be proven do not offer resume. Inspection bounds are
128 runs, 8192 events, 32 MiB of journal input and 256 facts/limitations; target
capture retains the existing evidence limits. File observation is optimistic,
not external-writer isolation or detection of an unobserved A-B-A change.
An unfinished request offering hosted tools stays unconfirmed even if no tool
preview arrived. Transport success alone does not prove hosted settlement.

Existing writes that the new observation cannot describe, including contained
symbolic-link targets, retain the writer's own validation and emit durable
`file_write_unobserved` records. They never become positive recovery evidence.
The old strictly observed paths remain strict. Outcome space is reserved before
effects, and journal or cancellation failures still refuse the write.
Each observed receipt is bound to the writer's opened root. A failed file
publication that created parent directories records an unknown outcome rather
than claiming that no effect occurred.

The full proof stays in the goal journal. General goal output, memory sources
and AAR preparation expose only `recovery_review_ref:{review_id,control_revision}`
through an explicit public event projection. C2 source text and hashes use that
same projection; pre-existing source bytes and hashes remain unchanged.

## Application decisions

Before the intent has a definition, Biv performs read-only intake. A
derived definition is recorded through intent CAS and pinned before agreement.
Once defined, a newer revision holds future work until explicit re-pin;
historical runs retain their original references.

Agreement requires a valid final plan against that defined intent. It records
the source and policy provenance but grants no permission. Subsequent stages
are Work/checks, review, closing comparison and acceptance. Failed checks or
unmet/unverifiable criteria may select a bounded repair cycle without changing
the original criteria, billing route or grant ceiling.

Before completing a goal, Biv must supply:

1. An ended candidate and settled children/processes.
2. Successful required checks bound to the candidate's observed target.
3. A valid original-criterion comparison additionally bound to that review and
   target hash.
4. Automatic acceptance of the still-current reviewed target.

Acceptance is persisted before goal completion. Recovery between those records
reconciles the acceptance and freshness; `all_met` or `run.completed` alone
cannot complete the goal. Automatic policy provenance remains distinct from
owner approval and from authenticated identity.
Runtime acceptance uses `source: "goal_policy"`, `human_identity: "unverified"`,
`goal_id`, `policy_sha256` and `comparison_run_id`. Manual acceptance keeps
`source: "local_api"`. Current automatic completion requires an evidence-scoped
Work, at least one complete successful command check with
`same_observed_state`, and a completed Plan run bound to the exact
`review_reference` target. The policy still owns criterion interpretation.

With `runtime.completion-audit.v1` an `accept` or `finish` is also refused
while the accepted run's tree (the top run that led it and every descendant)
has [completion audit](core-contract.md#completion-audit) findings. A claim
is answered by a passing review check of its kind; marker lines are not. The
refusal does not hold the goal: `last_result` has `outcome: "failed"`, an
`error` naming the completion audit and `audit`, the findings each with its
`run_id`, and the policy repairs the code or the claim in a new run.

## Budgets and actions

All goal runs, descendants, generation attempts, retries and compactions count
against the aggregate budget. Reserve before launch; uncertain attempts are
not refunded. Biv initially limits repair cycles to three. Budget exhaustion
never becomes success and resume never replenishes usage implicitly.

A goal run's granted file changes, commands and process actions run without a
mid-run hold, as outside a goal; each is still checked against the goal's
current state, deadline and grants. `routine_commands` are validated and
recorded but hold or release nothing. A template with `approval_policy:
"ask"` holds each granted action for an exact operator decision; one with
`"guarded"` holds only the calls classified as dangerous, and refuses them with
`needs_owner` when the goal is unattended. Denial,
timeout and restart never become approval. Plan agreement and acceptance cannot satisfy an action
hold. The worker cannot approve actions or loosen the admitted policy.

Agent-started work uses the selected OAuth subscription route. API-key work
requires a separate exact-goal operator assignment; declared caller metadata
alone cannot supply it. Descendants and repairs inherit that restriction.

This runs on the chosen trusted Mac host. The installed policy program and
authorized commands are trusted application code. Command matching does not
prove that code has no hidden effects, and local API receipts do not prove
authenticated-human identity. No OS-isolation claim is made.

## Model slots and plan limits

`model_slots` in a goal specification lists the
[model slots](model-catalog.md#model-slots) its runs may name. The template
keeps an explicit route, used by every run that names no slot, including
reflection without a slot. A policy submission may set `model_slot` to one of those
names and leave `provider`, `auth`, `model`, `reasoning` and `auth_binding_id`
empty; any other name holds the goal. Admission resolves the slot by plan
limits and records `model_choice`; the run carries that subscription route
instead of the template's.

When every route of the slot is at or below its stop line, nothing is admitted.
The goal stays active, records `plan_limit_wait` with the reason and earliest
reset in `reason`, waits until that reset (15 minutes when none was reported)
and retries the same frozen operation. A pause, stop or engine shutdown ends the
wait; the goal deadline still applies. While it waits, `plan_wait` holds the
slot, its stop line, the earliest reset and each route's last reported plan
(`role`, `provider`, `auth`, `model`, `left_percent`, `reset_at`); it is
cleared once the operation is admitted or ends otherwise.

With `runtime.model-slot-availability.v1`, when no route of the slot has a
usable sign-in ([model catalog](model-catalog.md#model-slots)), nothing is
admitted either. The goal stays active and records `slot_unavailable_wait` with
the reason in `reason`; while it waits, `slot_wait` holds the slot, each route
(`role`, `provider`, `auth`, `model`, `reason`) and `checked_at`, when
admission checked them. It looks again every 15 seconds and as soon as the
Claude Code route is turned on or off. Once a route may be usable it retries the
same frozen operation by itself, so a sign-in needs no further step from the
owner; a changed reason records a new wait. A pause, stop or engine shutdown
ends the wait, the goal deadline still applies, and `slot_wait` is cleared like
`plan_wait`.

## Graphs under a goal

With `runtime.goal-graphs.v1`, a lead run with a delegation budget may issue
each batch as one [graph](graphs.md#graphs-under-a-goal) through `task_graph`.
Its nodes are admitted as children the lead spawns, within the goal's grants,
and keep `model_slot`, `batch` and `role`. Before each node starts, its slot
passes the switch and stop lines again; a node held at the stop line waits for
the reset with its deadline paused, and the goal itself stays active. The
optional `limits.graph_reads` (1 to 16, default 3) caps how many read-only
nodes of the goal's run tree run at once; writers stay serialized. With
`runtime.goal-write-scopes.v1` nodes may carry a
[`write_scope`](graphs.md#write-scopes): writers with disjoint scopes and no
exec run at once, up to the optional `limits.graph_writes` (1 to 8, default 2),
while a writer with exec or without a scope still runs alone. With
`runtime.goal-slot-tasks.v1` the optional `limits.slot_tasks` maps a model slot to
how many child runs of the goal may run on it (1 to 16, at most 16 slots); a new
or continued child past the cap is refused as a conflict, the members of one
team or graph counted together. A control `limits` change applies to nodes that
have not started yet.

Every Work node of one graph shares a baseline taken when the graph is
admitted, so a closing review of any of them, normally the earliest created,
covers all of that graph's Work work. A relay that spawns Work children
without a graph is unchanged: each child takes its baseline when it starts, and
the review of the first one covers the later ones.

A `check` of a Work node of a write-scoped graph waits for the barrier: it is
refused until every node of that graph has ended, so the agreed checks run on
the merged tree. Its `goal_check` run records `check_tree`, the tree's
fingerprint before the first check and after the last. If the tree changed
meanwhile, the operation's `last_result.outcome` is `undecidable`, not
`succeeded`, and a review citing those checks binds them as `undecidable`, so
the policy cannot accept on them; run the checks again on a still tree.

## Memory gate points

With `runtime.memory-gate-points.v1`, a policy `submit` may set
`memory_gate: {"point": …}` on the run it submits; every other field follows
the template rules as before. Send `detour_return` on the first lead turn after
a Batch (a `task_graph`) ended whose end did not reach the turn that
submitted it (see below), `scope_check` on the lead's repair turn
(`repair: true`) after a check or the closing comparison found unmet criteria,
and `intent_comparison` on the closing comparison run (`mode: "plan"` with
`review_reference`, `source_run_id` and `source_sequence`). The run's first
model request then carries, once, the decision-point message restating the
goal's intent (identifier and definition only) and the boundaries, journaled
as `memory_gate`; see [memory](memory.md#policy-gate-points). The run needs
the template's memory scope; another point, or the field on a template, check
or reflection, is refused and the decision holds the goal. With
`runtime.memory-controls.v1`, `plan_agreement` is also admitted on the goal
template and its first agreed run; the original policy points remain restricted.
All scoped policy-owned goals, including older marker-less templates, use owner-note reference restatement from existing
GoalNote revisions, deduplicated by `gate.note_revision`, with
`gate.suppressed:"memory_off"` when disabled. The actual note is unchanged.
Fresh steps inherit source/previous-lead restrictions without binding all goal
sessions to one control or changing the frozen request's grant ceiling.
Delegated children
do not inherit it. The policy still never calls `POST /v1/memory/gate`.

With `runtime.memory-detour-return.v1` the engine restates a return inside the
run itself: in a goal run with a memory scope, each graph the run submitted
gets one `detour_return` restatement when its end first reaches the run,
right after the turn's tool results that report it (`task_graph_status`,
`task_graph_cancel`, or `task_wait`/`task_status` on a node) or after the
adopted node results that complete it, journaled as `memory_gate` with
`graph_progress` naming the graph; see
[memory](memory.md#side-path-return). A lead cannot complete while its graph
runs, so the policy point is left for a graph whose lead turn stopped first
(cancelled, failed, deadline, turn limit, restart): set `detour_return` on
the next lead turn for an ended graph of the finished turn that has no
`memory_gate` with its `graph_progress.graph_id` in that turn's journal.

## Stop rules

A repair decision is a checkpoint. It may cite, in `failed_checks`, the
`command_finished` receipts of the required checks it addresses; the engine
reads them from its own journals and holds the goal when a citation is not a
failed command of one of this goal's runs. At each checkpoint the engine also
captures the template's evidence scope and records `progress` on the goal: the
checkpoint count, the workspace digest, a digest of the cited receipts and the
failed checks. Each failed check carries `first_error`, the line of its output
that names the failure: the first file position (`path:line: message`), else
the first line with an error word that is not a bare summary, else the last
non-empty line, without escape sequences and at most 240 characters.

The engine holds the goal, naming the rule in `progress.stop`, when:

- `repeated_failure`: a check the previous checkpoint's repair cited is cited
  again, so it failed again after a repair;
- `no_progress`: two checkpoints in a row brought neither a change to the
  scoped workspace nor different failure evidence.

With `runtime.goal-repair-advice.v1` a repair decision may also cite, in
`advice_runs`, completed read-only runs of this goal (no write or exec grant)
that started after the previous checkpoint and whose answers informed it. The
engine checks each run from its own records and holds the goal on a citation
of any other run, of the same run twice, of a run an earlier repair cited, or
of a run that started before the previous checkpoint (`progress.checked_at`
records when each checkpoint was judged). A repair that cites such new advice and addresses
a check the previous repair also cited runs once instead of stopping by
`repeated_failure`: the check is recorded in `progress.advised_checks` and the
runs in `progress.advice_runs`. The same check failing again after its advised
repair holds the goal, even with new advice. Likewise a repair that cites new
advice at a checkpoint `no_progress` would hold runs once
(`progress.stall_advised`); the next stalled checkpoint holds the goal, even
with new advice, and a checkpoint that brings a change or new evidence clears
the mark.

An application `hold` may name the relay stop it decided in `code`:
`beyond_intent` (the next step needs more than the agreed intent),
`consequential_action` (an irreversible or outward action needs the owner) or,
with `runtime.goal-policy-error.v1`, `policy_error` (the policy could not take
its step, for example because a read it needs failed).
The engine records it in `progress.stop` beside the two rules above; any other
code is invalid policy output. A command a run tries outside its
authorizations still waits as an action decision in the goal's activity, not
as a stop code.

An operator resume clears `progress.stop` and lets the held repair run once;
the next checkpoint is judged again. Beyond these rules only the goal's
`repairs` limit bounds a repair loop.

## Engine-run checks and agreed starts

A `check` decision names an ended Work run of the goal and 1 to 64 agreed
check commands (`argv`, optional `timeout_seconds`). The engine admits a
`goal_check` run from the template (`goal.purpose` `goal_check`,
`goal.check_of` the Work run, `checks` the commands; exec only, the
template's evidence scope). It runs each command in order through the same
`run_command` path, authorizations, evidence observation and journal as a
model's call, with no model call; a failing check does not stop the next. The
Work run must be ended and share the workspace and evidence scope, and the
goal needs its exec grant. A review of the Work run may cite the check run's
`command_finished` events; each is bound to the reviewed target as before, so
acceptance reads them like the run's own checks, and a repair may cite them as
failed checks. A check run makes no model request, so it does not set the
session's route: the next turn measures a route change from the last run that
asked a model. Its results have no model call to answer, so every route reads
each one as user text, `[engine result check-N]` (`, failed` for a failed
check) and then the result.

A goal specification may seed the policy's application checkpoint with
`checkpoint` (one JSON object, at most 64 KiB) for a goal that starts from
work the owner already agreed; the policy still verifies whatever it relies
on. Re-pin resets it like any checkpoint.

With `runtime.goal-source-runs.v1`, `source_runs` (at most 8) names ended
runs made before the goal that it continues, such as the plan the owner
agreed. Admission checks that each exists, has ended and is in the template's
workspace and, when the template names a session, in that session; the server
checks that the creator may read each. The policy's capability may read
exactly these runs besides the goal's own, not their tasks, whatever memory
scope they used (memory routes keep their own rules), and the goal's
runs may name one as `source_run_id` and continue its session up to it. Any
other run outside the goal, including a later run in that session, still
fails a goal run's admission.

## Existing mechanisms and decisive checks

`queue_execution.go` already reserves a frozen request and reconciles an
uncertain submission by request ID. The goal driver reuses that ordering, not
the queue's “predecessor completed” criterion. Graph recovery remains
reconstruction only; it does not restart a stopped goal.

`Accept` in `review.go` already checks idle work and freshly observes the
reviewed target. Goal acceptance extends its provenance and idempotency while
preserving those checks.

Verification targets are crash gaps around reservation/admission and
acceptance/completion, stale intent/target revisions, stop-versus-dispatch races,
inherited budget exhaustion, invalid policy output and attempts to substitute
automatic agreement for operator approval. No default runtime or real account
is needed for these fixture gates.

Executed checks include `TestGoalPauseAndStopSurviveProgressAndRestart`,
`TestGoalModelBudgetStopsBeforeAnotherProviderCall`,
`TestGoalRestartHoldsInterruptedRunUntilExactReconciliation`, and
`TestGoalCompletionUsesActualChecksReviewAndPolicyAcceptance`, under
`go test -race -shuffle=on -count=1`. The completion fixture uses the real
private Unix core, installed test policy and `/usr/bin/printf`; changing the
target after review holds acceptance. Provider adapters are deterministic
fixtures. These checks do not establish live model judgment or subscription
account acceptance.

The independent-client gate is
`TestGoalWithIndependentBivPolicyAndBoundedRepair` with `-tags client_live`
and `BIV_TEST_BINARY` selecting a separately built Biv. It drives the
public creation/control/read CLI, preserves native intent members, fixes a real
failed command through read-only repair, and checks that exhausted repair
budget yields `incomplete` without acceptance. `TestGoalAskPolicyCommandWaitsForExactOperatorDecision`
and `TestGoalChildrenShareTheAttemptBudgetAndDeadline` cover exact action
decisions and inherited aggregate limits.

## Optional memory and durable completion

Acceptance can request `continue_to_finish`. The runtime persists the exact
accepted `finish` reference and can complete it without another policy/model
call when optional maintenance exhausts a budget or the policy fails. Startup
recovers this continuation from the original acceptance receipt, including
while paused. An explicit resume may then finish past the deadline without
extending limits or spending another decision. Current intent, policy and
workspace evidence still have to match; pause and stop remain effective.

Without `aar` or `model_slot`, `reflect` admits one same-route, fresh-session run with `purpose:
"memory_reflection"`, one turn, zero retries/delegation, no tools, at most
2,048 output tokens and 45 seconds. Its source/target manifest is frozen and
the memory-write selection is rechecked immediately before admission.
`remember` consumes the exact final assistant-event digest and strict JSON
proposal. It applies up to eight source-backed CAS changes with runtime
provenance and stable per-item request IDs, stopping after the first error.

`Goal.memory` records the separate reflection/storage outcome and original
item receipts. Startup reconciles committed items without applying changes,
even if interrupted before `memory_result`. An explicitly resumed pending
batch consumes those receipts rather than writing them twice. Later policy
errors and `finish` preserve terminal memory outcomes. Optional `memory_state`
and `memory_reason` on finish may report only a bounded `skipped` or `failed`
disposition; they cannot claim successful storage or replace a terminal report.

The real-core regression cases cover malformed finish/policy output after
storage, partial writes, tool-call rejection, run/model budget limits,
stopped receipt recovery, an acceptance gap followed by deadline expiry, and
grant revocation between freezing reflection and run admission. The independent
Biv gate also covers automatic new memory, correction of unresolved/expired
notes, and retaining an invalid proposal's original rejection reason.

### After action review

`runtime.goal-aar.v1` adds `aar: true` to the `reflect` operation, beside
`request`, `targets` and `sources`. The optional slot is `request.model_slot`,
as for policy run submissions; its request leaves `provider`, `auth`, `model`,
`reasoning` and `auth_binding_id` empty. There is no top-level `model_slot`.
AAR permits
an active goal without acceptance as well as an accepted goal. Pause and stop
still prevent decisions. A reflection or its plan-limit skip records memory,
so later resume and acceptance cannot start a second reflection.

Without acceptance, the engine fills `source_run_id` and `source_sequence`
from the most recent ended top-level run of this goal and its final event,
ignoring the policy's source values. Running runs and children cannot become
that source. With no ended run, both fields stay empty. `remember` consumes
the resulting reply while the goal is still active; the policy then holds
or finishes the goal.

The engine freezes `aar` in the existing reference data, within its total
128 KiB. Sections are `intent`, `comparison`, `progress`, `checks`, `reviews`,
`owner`, and `failures`, each `{"items":[...],"truncated":true?}`. They hold the
pinned intent definition, closing comparison's final reply, checkpoint/stop
progress and repairs used, command/exit-code/first-error receipts, review
receipts or final review replies, owner interjections and goal notes, and
events carrying `failure_reason`. Items carry `ref: {run_id,sequence,sha256}`
and `data`, plus an exact memory `source` where available. For goal journal
items the reference's `run_id` is the goal ID; the memory source resolver
recognizes that journal. Intent and note items also supply their canonical
`intent_id`/revision or `goal_id`/note source. Items are newest first with
deterministic ties. Each section is capped at 16 KiB, then the largest
remaining section loses oldest items until all reference data fits 128 KiB.
A cut section sets `truncated`; nothing beyond the frozen evidence can become
an AAR proposal's source. Without `aar`, existing frozen bytes stay unchanged.

`runtime.goal-aar-self-targets.v1` adds engine-selected targets only to
`aar: true` reflections of owner-created goals, using the same owner test as
the identity and self blocks. The policy's capability remains unchanged.
The template's `memory_scope` selects user records for `user` or `all`, and
records in the goal's workspace for `workspace` or `all`. Only typed
`lesson` records with `subject: "self"` and state `held` or `active` qualify;
retracted, expired, erased and forgotten records are excluded.

The engine orders held records before active records, then newest revision
first, breaking ties by scope and name. Records already in the policy's
targets keep their policy entry and are not added again. The remaining
list stops at 16 records or the first record whose addition would put its
serialized entry array over 24 KiB, including brackets and commas.
The policy's existing 16-target limit applies only to its own list.
Engine entries follow policy entries in the frozen reference `targets`;
their current revision and entry SHA-256 are appended to the frozen
operation's existing `targets` manifest. No new record field is required.

`remember` may revise or retract these targets only at their frozen revision,
and their existing sources remain admitted, including sources from another
workspace for a user record. As background learning it never replaces,
withdraws or merges a note on the memory list: a revision of one is kept as an
unresolved newer revision, and a retraction or merge of one is
`background_note_change` (`D-M7`), except a presumption's D-M2 path
([memory.md](memory.md)). Restart and resume reuse this exact list and
never query the ledger to select it again. These targets count toward the
128 KiB total; the existing trimming pass removes oldest AAR evidence from
the largest section, never targets. Agent-client goals receive no additions.
Reflections without `aar` retain identical bytes, and old frozen operations
and goal records recover without engine-selected targets.

A named slot uses normal primary/fallback resolution without waiting.
If every slot route is stopped, the template route is used only when its
reported plan left is above that slot's switch line or unreported. Otherwise
no run is admitted: `goal.memory` has `state: "skipped"`, `reason: "limit"`,
and `last_result.outcome` is `skipped`. An unknown slot uses the template.
The slot is resolved at run admission, including after restart, together
with permissions, goal state and budgets. Without a slot the
same-route rule remains.
Template fallback retains the requested slot and records
`model_choice.candidate: "template"`, `reason: "reflection_fallback"`, so a
retry identifies the original choice without resolving or running again.

AAR output is `min(template.max_tokens, 4096)`, or 4096 when the template
has no token limit; its timeout is 90 seconds, independent of the policy's
request limits and a shorter template timeout. The goal deadline still applies.
All other reflection
limits remain: fresh session, one turn, no tools, retries or delegation.
Its version-2 reply may add
`aar: {"intended":"...","happened":"...","why":"...","sustain_improve":"..."}`.
Each section is 1..1024 bytes of English, without secrets or hidden format
characters. Invalid AAR content is omitted while the proposed changes are
still decided. `goal.memory.aar_error` records
`{"rule":"A1","section":"intended","check":"cjk"}` even when all items are
adopted or there are no items. `section` names the first failing section in
`intended`, `happened`, `why`, `sustain_improve` order, or `""` if the AAR
object cannot decode. `check` is `decode`, `empty`, `too_long`, `invalid_utf8`,
`invisible` (including NUL), `cjk`, or `secret`. State, reason and counts
follow the item decisions, including `failed` if every item is rejected and
`no_changes` for an empty proposal. An invalid remaining envelope still fails
the reply. Ordinary extraction still rejects `aar` as an unknown field.
`remember` stores validated text in `goal.memory.aar` and decision counts in
`goal.memory.counts`, using the decision counts shape:
`{"presumed": N, "identity": N, "self": {"sustain": N, "improve": M}}`.
`presumed` is always present; zero `identity` and absent `self` are omitted.
Each self item retains its side, units and confirming unit. Identity writes
remain forbidden in reflection (`I1`). Receipt recovery restores the
committed counts, valid AAR or `aar_error` without repeating writes. Old memory
records need none of these fields; records with state `failed`, reason
`aar_invalid` and rule `A1` remain readable.

Owner-created goal templates may carry `identity_default`, checked against
the owner-scope caller at creation. Every memory-enabled lead/goal run loads
identity and confirmed self lessons; spawned tasks and graph children do not
load those blocks. Explicit briefings may name active self lessons for the
child's related recall. See [memory](memory.md#identity-and-self-lessons).
