# Stateless goal policy

`biv goal-step` reads one version-1 `GoalPolicyInput` JSON object from stdin
and emits one `GoalDecision`. It requires an explicit absolute `core_socket`
inside the input. Global CLI flags, default socket discovery, public goal
creation/control and the TUI are not part of this command.

Biv Core invokes the selected policy artifact and owns its lifetime, journal,
operation IDs, execution, budgets, permissions and restart recovery. The worker
does not start models or processes, modify workspace files, submit runs, mutate
intents, create reviews, accept work or decide approvals. It proposes exactly
one operation; Biv Core decides whether it may execute.

## Verification scope plans

When the engine advertises `runtime.graph-evidence-plan.v1`, new interactive
relay proposals include a hidden `biv-evidence` block with version 1,
explicit `required_inputs` and optional `artifact_paths`. The client requests
observed inputs and non-deliverable artifact roots, not guessed exclusions.
A newly requested plan without a valid scope is incomplete; recorded plans
that predate this instruction remain readable with conservative old behavior.
The selected evidence paths remain the ceiling. `StartRelay` pins the observed
plan into `template.evidence.graph_plan` without changing the caller's scope.

Each submitted graph may add observed `evidence_inputs`. Its effective scope
unions the pinned inputs and every writer's write scope; broader command or
delegation effects remain conservative. Closing verification checks the pinned
template digest, original submitted graph and immutable baseline, not a
model-written claim that the scope is adequate. Artifact metadata and complete
source identity are separate from bounded retained text. Incomplete source
identity is never acceptance.

Later Work work reuses the earliest admitted Work's complete pre-effect
baseline across success, failure, cancellation and interruption. A copied
`workspace_baseline` records `workspace_origin` pointing directly to the
original committed observation. Closing checks verify the same-goal original
admission and unchanged observation, then the original submitted scope and
coverage of the later requested union. A new dependency outside that anchor
requires a new pinned plan before effects; it cannot disappear from the review
or be guessed into an artifact.

With `runtime.graph-evidence-ceiling.v1`, a new command-enabled relay pins
`graph_plan.anchor_ceiling: true`. Its first Work observes the full already
selected template ceiling before effects, keeping explicit inputs and write
targets first within the retained-text budget. This permits later repairs
using existing command authority without expanding the historical baseline.
Child grants remain unchanged. Older narrow baselines stay narrow.

When available, `append_file` adds only the new suffix under the observed
`expected_sha256`, preserving the existing bytes. `read_evidence_file` reads
only the fixed original baseline and reports the current target hash separately.
`append_file` with `restore_baseline: true` restores that original and adds
the suffix atomically; an empty suffix restores exactly. Recovery requires
complete retained bytes and the existing write grant and scope. Missing
historical content or a stale target hash is an explicit failure.

A read-only lead stopped by a bounded technical failure can start a fresh
lead within the existing repair budget. The policy verifies the original
admission and exact committed failure, passes bounded previous TASK reports
as reference data, and preserves completed Work evidence. It does not grant
control of the previous team or replay completed effects. Pauses, cancellation,
unresolved approvals, authentication, permissions and quota failures remain
stops requiring their existing resolution.

## Bounds and replay

Input and output are limited to 2 MiB. The application checkpoint is limited
to 64 KiB. A policy evaluation has a 20-second context, at most 128 HTTP
requests and 64 MiB of aggregate response bytes, since a closing review reads a
whole Work run. Its transport rejects every
non-GET request and redirects. Exceeding an observation limit cannot produce
success.

The decision echoes the exact input `goal.sequence` and `goal.policy.sha256`.
Its checkpoint records the pending stage, expected operation kind, issue
sequence, previously consumed operation ID, exact intent and original evidence
references. A pending stage requires a new successful result and checks the
admitted run's goal/operation lineage. Missing results, event gaps, a failed or
interrupted run and a mismatched source hold progress. Repeated evaluation of
the same input and original core evidence returns identical JSON.

Model-facing budget version 2 preserves the goal's `updated_at` as
`observed_at`, includes its absolute deadline and reports nullable
`remaining_ms` at that recorded instant. It never substitutes the policy
worker's current clock, which would change a retry payload. The configured
output value is an `output_token_hint`, not a promised provider-enforced cap.
Neither these observations nor concise planning guidance changes admitted
model, effort, command grants or required checks.

Successful operation results use `outcome: "succeeded"`; a submitted run's
separate receipt must additionally report `state: "completed"`. These are not
interchangeable states.

A hold preserves the pending result in the application checkpoint. If the
runtime records a hold operation result, an explicit resume can still reread
the original evidence. A hold does not authorize a retry or undo an operator
stop. Changing the defined intent requires an explicit runtime re-pin that
resets application progress; the worker never silently substitutes the latest
revision. Definition admission is the sole expected pin change during intake.

## Intake and agreement

An undefined intent starts read-only Plan. Its final assistant text must
contain exactly one separate block:

```biv-intent
{"version":1,"definition":{"objective":"Requested outcome","scope":["parser"],"exclusions":["UI"],"constraints":[],"criteria":[{"id":"c1","text":"Observable completion condition"}]}}
```

Only `definition` is derived. Original input, caller and unknown/native
document members survive unchanged, including large JSON numbers. Duplicate
keys, unknown block members, duplicate blocks and invalid definitions are
rejected. The returned `define` operation cites the exact assistant event and
document CAS revision; it does not write the intent itself.

Planning then uses the exact recorded defined intent. It always ends with a
plan block: the answer without a plan that ordinary Plan gives an
information-only message is not accepted in this phase. Its valid final
`biv-plan` must include verification steps and a separate `biv-checks`
block before the plan:

```biv-checks
{"version":1,"checks":[{"step_id":"verify","argv":["go","test","./..."],"cwd":"/absolute/workspace"}]}
```

New automatic plans also require a valid `readiness` record with `ready: true`,
an observed basis, no unresolved gaps and a reasoned design choice. A missing
or blocked record holds before agreement. A selected native `work` policy is
retained with the exact plan. See [native work](native-work.md) for both shapes.
Planning retains the authoritative workspace observation after definition.

Every verification step must have at least one explicit required command.
Commands use the exact absolute goal workspace as their working directory:
`run_command` has no per-call cwd selection. Subdirectory selection must be
expressed through command arguments. The check manifest is limited to 32 KiB. Agreement pins the
plan's original event and these required checks in the checkpoint. Checks are
not permissions, and a model proposal never grants permission.

A goal's Work and TASK runs run the commands their work needs under the goal's
grants. Biv Core records `routine_commands` but holds nothing on them; it waits
for an action decision only when the run's `approval_policy` is `"ask"`. The
actions reserved for the user (deleting outside the task's own files, public
pushes, deploys, sending anything outside, secret access) are an instruction
to the model, not a mechanical hold:
`protocol.GoalCommandInstructions()` tells those runs never to take one and to
stop and report when the work needs one.

Work preserves the template's route, model settings and evidence scope and
uses only current goal grants. Automatic Work requires an explicit evidence
scope and execution grant. Profile browser mode is excluded by Biv policy.
Plan requests omit `evidence`, as required by core goal admission; their
comparison references still bind the Work's original review scope and target.

## Relay start from an agreed plan

The user agrees a plan once, in the ordinary Plan flow, and the relay then
continues on its own (spec section 10). A Plan request the user may start as
a relay adds `protocol.RelayPlanInstructions()`, so its plan reply also carries
one `biv-intent` definition and one `biv-checks` block. The user agrees
all three together.

`Client.StartRelay` takes the Work request the screen would have sent, the
plan run, the user's original words, the installed policy digest and the
limits. It reads the plan's final reply again, records the original words as
an intent and the plan's definition as its next revision, and admits a goal
whose checkpoint is seeded at stage `agreed` with the plan reference and the
pinned checks. The template gets the whole workspace as its evidence scope when
it has none, the pinned commands are recorded as routine commands, and the goal names
the model slots `plan` and `work`, plus `review`, `light`, `consult` and the work
slots (`engineering`, `frontend`, `design`, `repair`, `documents`, `research`,
`explore`, `visual-check`) where Biv Core has them (`GET /v1/models/slots` under
`runtime.model-slots.v1`). Plan and Work runs use their slots. The lead names a
TASK's slot by its work: Work work on `engineering`, `frontend`, `design`,
`repair` or `documents`, the rest on `work`; read-only work on `research`,
`explore`, `visual-check` or `review`, still in mode plan. The plan run is the goal's source run
(`source_runs`), so the policy may read it and the goal's Work continues the
plan's session; an engine without `runtime.goal-source-runs.v1` refuses the
start before anything is written. The goal is then resumed.

At stage `agreed` the worker proves the plan reply and checks are still the
ones in the seed and goes straight to Work from that plan, or to its lead
(next section); there is no second intake or planning. Changed checks hold the goal. The policy digest is that of
the installed Biv executable (`biv-core policy install`); a goal pins it.

A step the worker cannot take, such as a read Biv Core refuses, holds the
goal with the error as its reason and, with `runtime.goal-policy-error.v1`, the
stop code `policy_error`, so a screen can say why in words.

## A relay led by Plan

When Biv Core offers `protocol.LeadFeatures` (`runtime.task-model-slots.v1`,
`runtime.task-continue.v1`, `runtime.goal-lead-delegation.v1`,
`runtime.goal-readonly-restart.v1` and `runtime.goal-checks.v1`), stage
`agreed` goes to the lead instead. The lead is the plan's Plan
conversation going on in its session: a read-only Plan turn (stage `leading`)
on the `plan` slot that may start 16 children. Every turn restates the intent
and the pinned checks. The lead hands batches to Work children (`task_spawn`
with mode `work`, model slot `work`, `role` naming the area and `batch`
numbering the plan batch), waits for them and reviews each batch. When the
goal has the `light` slot, the lead also hands search and reading sub-tasks to
read-only Plan children with model slot `light`. The policy accepts a child
on `review` or `light` as a Plan run, on `plan` or `work` as a run of that
mode, and any other slot holds the goal. A fix or an
answer goes back to the child that built the area with `continue_run_id`, also
in a later turn; a review or checking child is never continued, so a new one
looks with fresh eyes. On a relay with Batches, every lead turn after the
first also names the relay's workers: for each area, its latest TASK run, its
conversation size (the input tokens of its last model request) and whether to
go on with it. The lead starts fresh, briefing a new TASK from that run's
report, when the conversation passed 100,000 tokens, and always on the
`review`, `consult` and `visual-check` slots. When the list cannot be read,
the turn says so and goes out without it. Biv Core gives those children the goal's grants and the
template's evidence scope and instructions; `StartRelay` sets the latter to the
Work application instructions plus `protocol.RelayBuildChildInstructions()`.

When Biv Core also offers `runtime.goal-graphs.v1` as the lead starts, the
checkpoint records `graphs` and every lead turn issues each batch as one
Batch: a single `task_graph` call whose tasks each set `batch`,
`model_slot`, `role`, `context` and `instructions`, with the shared names and
formats in each task's context. Work tasks use slot `work` and run one at a
time, linked with `after` when order matters. Read-only lookups and checks are
separate `plan` tasks on slot `light`, or `plan` when the goal has no
`light`, and run in parallel up to the goal's `limits.graph_reads`. The lead
follows progress with `task_graph_status`, waits for every task with
`task_wait`, assesses the results against the intent before the next Batch
and calls a task accomplished only with evidence. Its own messages, which the
owner reads, use Batch n, TASK, PHASE n, COMMIT with its unit ("PHASE 1
committed") and ASSESS, never the engine's words for the request. A PHASE is a
phase of the whole relay, as ADP 3-0, *Operations* (21 March 2025), chapter 4,
paragraph 4-18 defines it: "A phase is a planning and execution tool used to
divide an operation in duration or activity." The lead numbers PHASEs on across
the relay, as it numbers Batches: a Batch's TASKs that go out first take the
PHASE after the relay's last one, also from earlier lead turns, and TASKs that
go out after others of the same Batch take the next ones. The Work
tasks of one Batch share a review baseline, so the closing review still
covers every change. Without the feature the lead keeps the `task_spawn`
instructions above.

When Biv Core also offers `runtime.goal-write-scopes.v1` as the lead starts,
the checkpoint records `write_scopes` and every Work task of a Batch gets
its Scope: a `write_scope` of the workspace-relative files or folders it alone may
change. The lead keeps the Scopes of one PHASE apart, links tasks whose Scopes
overlap with `after`, puts command work (builds, formatters, tests) in a task
of its own, which runs alone, includes a shared file such as a lock file or
generated output in exactly one Scope, never combines `write_scope` with
delegation, and says Scope, not `write_scope`, to the user. Biv Core refuses
overlapping Scopes without `after` and writes outside an Scope, and runs Work tasks
with separate Scopes and no exec side by side, up to `limits.graph_writes`.
A check of such a Batch ends `undecidable` when the files changed while it
ran. The policy then runs the same checks again, at most twice, with the reason
in `check_reruns` and `check_note`, and after that holds with "the checks could
not be judged: the files changed while they ran, also after running them again
2 times". Resuming that hold starts a new round. An undecidable check is never
reviewed or accepted. Without the feature the lead and its checks are
unchanged.

A turn ends with one `biv-lead` block:

- `check` with `step`: a batch is built and reviewed and more follow. Biv Core
  runs that plan step's pinned checks against the same child as `done` below
  (stage `batch-checking`), and the next turn starts with their result, passed
  or not; the lead decides what follows.
- `done`: Biv Core checks the relay's first finished Work child, the
  earliest-started one. Its baseline precedes all of the relay's changes, so
  the review and the comparison see them all. Review, comparison and
  acceptance follow as for a Work.
- `ask`: the goal holds with `Plan asks the user: <question>` and keeps the
  turn's result. The user answers with a note; resuming starts the next turn
  with it.
- `continue`, or no valid block: another turn.

Notes that arrive during a lead turn go into the next turn after
`RelayNotesHeader`, without a separate Plan reading. A failed check or review
goes back to the lead as a repair turn carrying the failure, instead of a repair
reading and a new Work. A child that did not finish does not stop the relay;
the lead handles it. A lead turn that was interrupted, as by an engine restart,
is followed by another turn of the same conversation, which checks what the cut
turn left. A lead turn that failed or was stopped holds the relay; resuming it
goes on the same way.

When Biv Core offers `runtime.memory-gate-points.v1` as the relay's policy
first runs (stage `agreed`), the checkpoint records `memory_gates`, and the
policy names a gate point on three runs it submits, each as
`memory_gate: {"point": …}`, so that run's first model request restates the
goal's intent and the boundaries once ([memory gate points](runtime-controls.md#memory-on-every-run)):

- `detour_return` on the first lead turn after a turn whose Batch ended:
  completed, failed or cancelled, since a side path that went wrong is where
  the lead most easily loses the intent (the policy reads that turn's Batches
  and records `detour_return` until the next lead turn). When Biv Core also
  offered `runtime.memory-detour-return.v1` as the policy first ran, the
  checkpoint records `detour_restated`: the engine itself restates a Batch's
  return when its end reaches the run, so the policy marks the next lead turn
  only for a Batch of the finished turn that ended (completed, failed,
  cancelled or interrupted) and that no `memory_gate` in that turn's journal
  names by `graph_progress.graph_id`, as when the turn stopped before its
  Batch ended. A relay that started without that feature keeps the rule
  above, even after the engine is upgraded;
- `scope_check` on the lead's repair turn after a failed check, review or
  closing comparison; when that turn is also the first after a Batch, it
  names only `scope_check`;
- `intent_comparison` on the closing comparison run.

Only a run whose template has a `memory_scope` takes it. Every other run, the
checks, the review and the lead's TASK children carry none; `StartRelay`
refuses a template with `memory_gate`. A relay that started on an engine
without the feature never names a point, even after the engine is upgraded.
The policy still never calls `POST /v1/memory/gate`.

## Owner notes during a relay

While a goal runs, what the user writes arrives as the goal control
`note` (Biv Core `runtime.goal-notes.v1`). The engine records it in the goal's
`notes` and does not interrupt the operation in progress. At its next decision
the worker reads the notes newer than the checkpoint's `notes_seen`. Instead of
going on, it keeps the result that just arrived in `consult` and proposes one
read-only Plan run (stage `consulting`) with the original intent, the stage
and the notes in order; its source is the latest Work. Plan answers the user
in a few sentences and ends with one `biv-relay` block:

- `continue`: the kept result goes on exactly as it would have.
- `repair`: the correction, inside the agreed intent, joins the repair context
  and a Work starts now. Before the first Work, or with repair findings
  pending, it joins the Work that comes next.
- `hold`: something beyond the agreed intent, a decision only the user can
  make, or a request to stop. The goal holds with Plan's reason; resuming goes
  on with the kept result and stopping ends the goal.

`notes_seen` then covers those notes, so each note is read once. An answer that
cannot be used holds the goal with the notes still unread, so resuming asks
Plan again. Notes are read after successful operations while the agreed work
can still change: intake, planning, building, checking, repairing, reviewing
and comparing. A note during the intent definition waits for the next result;
notes after acceptance are kept but not read.

## Review, comparison and completion

The worker selects the latest actual `command_finished` receipt matching each
pinned argv/cwd pair. It does not infer tests from names, assistant claims or
unexecuted calls. Required commands must exit zero with complete retained
output.

When Biv Core advertises `runtime.goal-checks.v1`, the Work's own check run
no longer decides. After each Work the worker proposes `check` with the
distinct pinned commands, and Biv Core runs them itself in a model-free
`goal_check` run for that Work. The worker proves the run is that check run
with exactly those commands, then selects its receipts for the review. A failed
or missing check goes to the bounded repair with its command, how it ended and
the end of its output, and the failed receipts are cited for Biv Core's stop
rules. The Work is told that only the engine's run decides. On an older
engine, checks are taken from the candidate Work run as before.

The returned `review` operation selects those exact event references.
Subsequent observation validates the original review event's digest, scope,
target and complete selected receipts. Every required check must have
`same_observed_state` binding. A stale or incomplete observation is never
accepted.

Closing Plan is prepared with `Request.review_reference`:
`{run_id,sequence,target_sha256}`. Its `biv-comparison` block must repeat
that exact optional reference. When the goal has the `review` slot, this
closing comparison with the original intent runs on model slot `review`, a
model family other than the lead's, instead of `plan`. The review must be an
original event inside the subject prefix. Standalone comparisons without a review remain compatible.
The worker reuses the existing original-criterion and successful-evidence
validation; `all_met` alone is insufficient.

The reviewer uses a fresh conversation without the author's transcript/fork.
Its quality verdicts cover checks, scope and coverage, bound to subject-prefix
evidence. New automatic acceptance requires the original criteria and the
scope and coverage verdicts met. The checks verdict judges the checks the user
pinned, which no repair within a relay may change: when it is not met it never
goes back as a repair but into the closing report as an `agreed-checks`
proposal, and a repair for another verdict leaves it out. That proposal also
goes into the project inbox, once per digest of the pinned checks. The closing
comparison also carries the engine's own results of every batch check
(`engine_checks`); like the review's checks it may cite them by run and
sequence, read from their own runs, which must be engine checks of the subject,
and counted as successful only when they passed. It carries, in `task_evidence`,
the engine's own records of the commands the relay's other TASKs ran through
`run_command` (argv, exit code, output tail; each TASK's latest four, 24 at
most), so a verification TASK such as a browser check can back a criterion;
such a record counts only when its command passed, and a TASK's own report
never counts. Missing quality, or a
non-met scope or coverage verdict, enters bounded repair; malformed evidence
holds. Old completed reports without quality remain readable without claiming
that this newer assessment happened.

A valid closing comparison that cannot verify a promise without a new user
decision or external authority may carry the existing `biv-relay` decision
block with action `hold` and a concrete reason. The policy holds immediately
without consuming a repair, keeps the pending comparison and never treats the
reason as approval. New notes use the existing consultation path; unchanged
input remains held. A malformed decision or a hold alongside a fully
acceptable comparison is a policy error. Older comparisons without a decision
block retain their bounded repair behavior. This does not turn weak agreed
checks alone into a stop condition.

Only a fully bound successful comparison produces `accept`. Only the original
automatic acceptance event for that exact review, target, goal, policy and
comparison produces `finish`. The worker does not freshly read workspace files
or claim to enforce target freshness; Biv Core rechecks the target at
acceptance and completion.

Failed required checks and unmet/unverifiable criteria can propose bounded
read-only repair research, followed by Work with the same agreement and
required checks. Repair cannot remove criteria or checks, change billing route
or expand grants. Biv caps repairs at three and respects a smaller core
limit. Exhaustion reports incomplete; with `runtime.goal-aar.v1` an after
action review runs first ([memory-reflection.md](memory-reflection.md)). Denied actions, uncertain command
effects, unsuccessful executions and malformed protocol evidence hold for
operator direction.

With `runtime.completion-audit.v1`, an accept or finish the completion audit
refused (`last_result.audit`) enters the same bounded repair, its findings as
the repair reason after `protocol.AuditRefusalHeader`, one JSON object per line
within 12 KiB, under the same repair budget and lead/Consult rules; it never
holds for the user. Any other failed accept or finish still holds for operator
direction.

This is trusted-host automation. Automatic agreement and acceptance are
application decisions, not authenticated-human approval or OS isolation.
Agent-started API-key work holds unless the core snapshot records a separate
operator assignment.
