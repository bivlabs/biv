# Delegated runs and teams

Biv Core uses its existing run engine and journals for children. A child
inherits the parent's route unless an allowed model slot selects another.

## Explicit budgets and grants

Enable delegation on a root request with `max_tasks` (1..16). `task_turns`
(0..256) adds a shared turn pool; 0 means none. CLI equivalents are
`--max-tasks` and `--task-turns`; both default to 0, disabled. A pool bounds
**all descendants**, not each generation independently. A child's entire `max_turns` allowance is reserved
at admission and is not refunded on early completion, failure or cancellation.
The root's own turns and generation retries remain separately bounded. This
is a turn reservation, not a monetary or total-token spending cap.

Children retain the parent's provider, auth, model, workspace, application
instructions and cache/context policy. With `runtime.task-model-slots.v1`, a
child of a goal's run may instead name one of the goal's `model_slots` in
`model_slot`; it resolves by plan limits like a goal run, and any other slot is
refused. With `runtime.run-task-slots.v1`, an ordinary run's request may list
`task_model_slots`, slot names with a cap each (`{"work": 4}`, 0 for no
cap), and its children may name one of those slots in `model_slot`. The child
resolves by plan limits as a goal run's does and keeps that route; a continued
child keeps its slot, which needs this run's consent too unless it is this
run's own. A child that names no slot keeps this run's route, its slot
included, without consent. The cap counts this run's children on the slot (new,
continued, or keeping this run's own slot), the members of one team or graph
included. Children never inherit
`task_model_slots`; each run sends its own. A refusal reaches the lead as JSON
with `refused`: `slot_not_allowed` (with `allowed`), `slot_task_limit` (with
`limit`) or `plan_limit_stop` (with `plan_wait`), and `tool_error`, so the lead
can do the work itself or try again after the reset. With
`runtime.model-slot-availability.v1` a slot with no route that has a usable
sign-in is refused the same way with `slot_unavailable` and `routes`, each
route's `role`, `provider`, `auth`, `model` and `reason`, also to a goal's lead,
so the lead can do the work itself or wait for the sign-in. With `runtime.task-continue.v1`, `continue_run_id` names an ended
child of the parent, or of an earlier run of the parent's session, at the head
of its session; the new child continues that session after its last run, on its
route, so a fix or an answer keeps the child's history, also when a lead goes on
in a new turn. Any other run is refused. With
`runtime.goal-lead-delegation.v1`, a goal's `plan` run (a read-only lead) may
admit `work` children whose write, exec and memory-write grants fit the goal's
grants instead of its own; the lead itself stays read-only, and every other
child stays within its parent's grants. Those work children work under the
goal template's application instructions instead of the lead's and carry its
evidence scope, so the engine can check, review and accept their work. A goal's
run may also give a child `batch` (0..64), the plan batch it works on; the
child's `task_request` keeps it for clients. Default child mode is `plan`, with
write, exec and further delegation off. Requested permissions must be subsets.
Output, turn and declared timeout limits cannot increase. An omitted or zero
child timeout uses the smaller of the engine default and the parent's declared
timeout, stored in the child run request. The original `task_request` stays
unchanged for exact replay. The live context also inherits the parent's earlier
deadline. Maximum depth is three child levels.
A child only receives further delegation tools when explicitly allowed.

Run receipts add `parent_run_id`, `root_run_id`, `team_id`, `depth`,
`deadline_at` and the original `task_request`. Every execution has a new run ID;
terminal tasks are not silently revived under an old identity.

## Tools and CLI

Eligible runs expose `task_spawn`, `task_team`, `task_list`, `task_status`,
`task_wait`, `task_send` and `task_cancel`. Leaf workers retain related-task
status/list/message tools, but not new delegation authority.

```sh
biv-core run --provider anthropic --auth api-key --model "$MODEL" \
  --workspace "$PWD" --mode plan --max-turns 4 --max-tasks 2 --task-turns 4 \
  --prompt 'Delegate two bounded read-only investigations, then combine the results.'

biv-core task spawn --run-id "$PARENT_RUN" --request-id child-1 \
  --prompt 'Read go.mod and report its module.' --mode plan \
  --max-turns 2 --max-tokens 128 --timeout 60
biv-core task list --run-id "$PARENT_RUN"
biv-core task wait --run-id "$PARENT_RUN" "$CHILD_RUN"
biv-core task send --run-id "$SENDER_RUN" --request-id update-1 \
  --text 'The relevant result is in the latest receipt.' "$RECIPIENT_RUN"
biv-core task cancel --run-id "$PARENT_RUN" "$CHILD_RUN"
```

`task team --run-id "$PARENT_RUN" --stdin` reads
`{"request_id":"group-id","tasks":[...]}`. A task item contains `request_id`,
`prompt`, optional mode/grants, and explicit `max_turns`, `max_tokens`,
`timeout_seconds`. They may not exceed the parent's limits. `max_turns: 0` (no
round limit) is accepted only when the parent has none and the root has no
shared pool; omitted or zero `timeout_seconds` uses at most the engine default
of 21,600 s and at most the parent's timeout. An explicit positive timeout above
the parent's limit is refused. `max_tokens: 0` keeps the parent's output limit; a positive
value may not exceed a parent's positive limit. IDs are unique per parent. Identical accepted submissions
return their original receipt; changed content conflicts.

Tasks may additionally carry `role`, `context` and `instructions` together.
The role is an application-selected identifier (at most 80 ASCII ID characters);
context is at most 32 KiB and task instructions at most 8 KiB. These fields are
recorded in the original `task_request` and appended as a labelled JSON brief
to the child's own prompt. Model-written instructions never replace or append
to the inherited system policy. The child receives a new conversation, not the
parent's whole transcript. With memory selected, an assigned child's recall
query follows its own task. A role alone cannot change the route, grants,
workspace, turn reservations or deadline. Reusing a request ID with a changed
role, context or instructions conflicts.

Biv Core carries and bounds this assignment; applications define professional
roles and their native methods. Existing tasks without an assignment retain
their earlier behavior. The same fields work in single tasks, teams and graph
nodes.

### Subscription-only task selection

Only these exact `role` / explicit `model_slot` pairs qualify for the optional
Fable route: `complex-requirements` / `plan`, `system-design` / `engineering`,
`technical-consult` / `consult`, `repeated-failure` / `repair`, `deep-research`
/ `research`, and `critical-review` / `review`. The slot must still have both
starter choices, efforts and 20% switch / 3% stop lines. A prompt, an inherited
slot, or a recorded choice cannot opt in.

**Claude Code does not enable this route.** The Anthropic OAuth backend must
confirm subscription coverage for the signed-in account and enforce a hard
block on paid overage throughout the call. Both the Fable and shared limits
must also be explicit, fresh and unexpired. Without that evidence the ordinary
pair applies. A ready graph node checks its recorded assignment again. A new
run cannot inherit a protected dispatch; name an allowed slot again.

When protected, `claude-fable-5-2` runs at `xhigh`. Its family-only alternative
is `claude-opus-5-5` at `xhigh`; the other subscription uses `gpt-6.3-astra`
at `xhigh` (`gpt-6.2-sol` at `high` for research). Consultation uses
`gpt-6.3-astra` at `max` in either case. The same sign-in, permission, quota
and reservation checks apply.

## Coordination and delivery

All group members are validated and durably recorded before any member begins
generation or workspace work. Admission failure cancels prepared members without
executing them. Shared-workspace mutating children are admitted sequentially;
an active delegated writer also fences parent write/command tool invocations.
There is no filesystem sandbox, checkout isolation or automatic merge. Background
processes and unrelated roots remain separate trusted execution scopes.

Parent completion waits for current children and adopts terminal results before
another model turn summarizes them. An in-flight instruction can wake that wait.
The child's immutable terminal record is the replayable delivery source;
`task_result` records exact child ID/terminal sequence and adopts the message
durably. A crash between completion and adoption does not repeat the child:
explicit continuation adopts undelivered results once. Direct status queries do
not consume that delivery.

Results include the full run receipt and at most 64 KiB of latest durable
assistant text, with `truncated` when needed. Complete native messages and events
remain in the child's journal and ordinary run event API. Failed/cancelled/
interrupted child states stay visible; `task wait` exits nonzero for them.
A completed parent means the coordinator ended, not that every child succeeded.

Agent messages carry runtime-bound sender/recipient metadata and use the
instruction queue at safe boundaries. They are labelled data, not user approval.
An agent-origin receipt cannot be retransmitted as a human instruction.
Cross-root messages/status access are rejected. Wait/cancel targets must be
descendants, avoiding ancestor-wait cycles. Omitted message recipient means the
sender's parent. Terminal recipients are not automatically resumed.

Root cancellation and failure cancel descendants; ancestor cancellation also
stops their owned process sessions. A session cannot be continued while its
descendant cleanup is still active. Restart marks unfinished runs interrupted,
never replays tools and preserves pending delivery.

## v1 API

- POST `/v1/runs/{id}/tasks`: one `TaskRequest`.
- POST `/v1/runs/{id}/teams`: `TeamRequest`, full member receipts.
- GET `/v1/runs/{id}/tasks`: related summaries and reserved root budget.
- GET `/v1/runs/{id}/tasks/{task}`: result; `?wait=true` waits without owning it.
- POST `/v1/runs/{id}/tasks/{task}/cancel`: cancellation request.
- POST `/v1/runs/{id}/task-messages`: request ID, text and optional `to_run_id`.

The private-socket operator API trusts the local owner. Model tools bind the
caller from the executing run, not from model-supplied sender fields.
