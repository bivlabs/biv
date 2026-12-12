# Dependency-ordered child tasks

An explicitly budgeted active parent can submit a graph. Biv Core validates
the complete graph and durably prepares all child records before any child
starts generation or tools. Biv submits intent and displays original
receipts; it does not schedule nodes.

`GraphRequest` has `request_id`, `nodes` and optional `evidence_inputs` when
the goal selects a [graph evidence plan](evidence.md). Each node has an ordinary `task`
request and optional `after` node IDs. Its node ID is `task.request_id`.
One graph has 1–16 nodes and at most 1 MiB of original prompt bytes. Duplicate
IDs/dependencies, self/unknown dependencies and cycles are rejected before
effects. Parent route, grant, depth and root task/turn budgets still apply.

All child records and deadlines are reserved at admission. **Waiting consumes
the node deadline.** A waiting node's underlying run is admitted/live but has
not executed a model/tool; use the graph node's `waiting` state for display.
Do not confuse the graph node ID, actual run ID and internal task request ID.
The internal task request ID is an opaque namespace containing colons and can
be longer than a normal caller ID.

Nodes start only after every prerequisite's actual run completed. A failed,
cancelled, interrupted or blocked prerequisite blocks its dependents without
starting their models. Independent read-only nodes may overlap. Writers are
serialized against active effects, related writers and live workspace
processes in the same root, except writers with disjoint
[write scopes](#write-scopes). A node's processes stop when it ends unless
started with `keep` (`runtime.process-lifetime.v1`); a kept process can
therefore hold later writers until it ends or is explicitly stopped.

Prerequisite node/run IDs and terminal event sequences enter successors as
attributed agent data. `task_status` reads the existing bounded output and
explicit truncation marker. This data grants no permissions. Model tools
`task_graph` and `task_graph_status` use the same runtime implementation.

## Graphs under a goal

With `runtime.goal-graphs.v1`, a goal's lead run with a delegation budget
(`max_tasks` above 0) issues a batch as one graph through `task_graph` and
reads it with `task_graph_status`, the same tools any delegating run has.

- Grants: each node is admitted exactly as a child the lead spawns. A read-only
  `plan` lead may give a Work node write, exec or memory-write only within
  the goal's current grants; such a node works under the goal template's
  instructions and evidence scope. A node asking for more refuses the whole
  graph before any node starts. Nodes keep `model_slot`, `batch` and `role`.
- Plan-limit gate: just before a node starts, its model slot is resolved again
  against the latest plan status, so every layer passes the same switch and
  stop lines admission uses. At the switch line the node moves to the slot's
  fallback route. At the stop line it does not start: it stays `waiting` with
  `reason` and `plan_wait` (as a goal's `plan_wait`), and the graph retries at
  the earliest reported reset, or after 15 minutes when none was reported.
  With `runtime.model-slot-availability.v1` a node whose slot has no route with
  a usable sign-in also stays `waiting`, with that `reason` and `slot_wait` (as
  a goal's `slot_wait`); the graph looks again every 15 seconds and as soon as
  the Claude Code route is turned on or off, and the node starts once a route
  is usable. Nodes on other slots still start. **A node held at the gate does
  not consume
  its deadline:** its remaining time is kept and restarts when it leaves the
  gate, and the node's new `deadline_at` is recorded then. The parent's and
  goal's deadlines still bound it; cancellation and goal stop still end it.
- Concurrency: at most `limits.graph_reads` read-only nodes (no write or exec)
  of one goal run tree run at once, 1 to 16, default 3. The rest stay
  `waiting` until one ends. Writers stay serialized as above unless their
  [write scopes](#write-scopes) are disjoint; at most `limits.graph_writes`
  such writers (1 to 8, default 2) run at once.
- Review baseline: nodes with an evidence scope (the lead's Work nodes) share
  one workspace baseline taken when the graph is admitted, before any node
  runs, and keep it when they start. A review of any of them, such as the
  earliest created, therefore covers every Work node of the graph whatever
  order they ran in. An incomplete admission baseline refuses the graph. A
  child spawned without a graph still takes its baseline when it starts.

## Write scopes

With `runtime.goal-write-scopes.v1` a node's `task` may carry `write_scope`:
1 to 32 workspace-relative paths to files or folders (Biv calls it the
node's Scope). The engine keeps the field name `write_scope`.

- Admission: each scope is normalized (cleaned, slash-separated, sorted,
  deduplicated, paths inside another dropped; `.` is the whole workspace) and
  kept so in `graph_submitted`. Absolute paths, paths that escape the workspace
  with `..`, empty entries, an empty list, a scope without `allow_write` and a
  scope with `allow_delegate` refuse the graph. Two nodes whose scopes overlap
  (one path equals or contains another, ignoring letter case) are refused
  unless one depends on the other through `after`, directly or indirectly.
  With `runtime.unified-work.v1`, ordinary `task_spawn` and `task_team` also
  accept normalized scopes while keeping their writers serialized.
- Enforcement: `write_file`, `edit_file` and `append_file` of a scoped node refuse a path
  outside its scope, a path with `..` and a path through a symbolic link, with
  the tool error `... is outside this task's write scope (...)`; nothing is
  written. Commands cannot be scoped: `run_command` and processes are not
  checked against the scope.
- Scheduling: a writer starts beside running writers of its root only when it
  and each of them is write-scoped without exec and no two scopes overlap, up
  to `limits.graph_writes` (1 to 8, default 2; graphs outside a goal use the
  default). Their file changes may then be in flight at once. **A node with
  exec stays serialized against every writer**, because a command may change
  any file; so does a writer without a scope, and live workspace processes
  still hold every writer. Overlapping writers run one after another.
- Barrier and integrated check: a graph with two or more write-scoped writers
  without exec is write-scoped. A goal `check` of one of its Work nodes is
  refused until every node of the graph has ended, so it runs on the merged
  tree. The `goal_check` run records `check_tree` after its last command: the
  evidence scope's fingerprint before the first command and after the last
  (`before`, `after`) and `verdict`. When the tree changed, or either
  observation is incomplete, `verdict` is `undecidable`, the check operation's
  `outcome` is `undecidable` instead of `succeeded`, and a review citing its
  commands binds them as `undecidable`, which acceptance refuses. Checks of
  other relays record no `check_tree` and are unchanged.

## Admission diagnostics

With `runtime.graph-admission-diagnostics.v1`, evidence preflight finishes
before child records or reservations are created. A failed preflight records
`graph_admission_failed` in the parent journal, with `graph_admission` fields
`graph_id`, `request_id`, `request_sha256`, `stage`, `cause`,
`retry_condition` and `execution_started:false`. Stages are `request`,
`budget`, `evidence`, `prepare` or `record`. The actual cause is retained,
not replaced by a generic child failure. An unadmitted graph has no completed
GraphView and consumes no child/turn reservations.

After the permitted input is corrected, a failed preflight can be resubmitted;
its failure event remains. Once admission succeeds, the existing exact
request-ID replay rules apply. A later preparation failure still stops every
prepared child without launching it. Each such run keeps the original cause
in `error` and `failure` with category `admission`, action `revise_request`,
outcome `not_started`, zero effects and `retry_safe:true`. If the parent journal
itself is unavailable, no durable diagnostic can be promised; its error is
returned. These records do not authorize broader inputs, forgive executed
tasks or change dependencies/deadlines.

A quarantined workspace preserves its original journals without appending a
new admission diagnostic. The original refusal is returned with its quarantine
condition; a proven intact retry may still return its original receipt.
After the owner releases a damaged node run (`runtime.recovery-release.v1`), a
restart does not load that graph: its record stays in the parent run's journal
and the graph endpoints answer not found.

## Receipts and observations

| Endpoint | Meaning |
| --- | --- |
| POST `/v1/runs/{parent}/graphs` | HTTP 201, original `graph_submitted` event |
| GET `/v1/runs/{parent}/graphs` | Current graph views for that parent |
| GET `/v1/runs/{parent}/graphs/{graph}` | Current graph view |
| POST `/v1/runs/{parent}/graphs/{graph}/cancel` | Explicit cancellation request, HTTP 202 with observed view |

The graph view carries `id`, `parent_run_id`, `root_run_id`, original `request`,
`nodes`, `state` and optional `cancel_requested`. Nodes carry `id`, `after`,
`task_request_id`, `run_id`, `state`, `reason`, a terminal child event
`sequence` when available, `plan_wait` while held at a goal's plan-limit
gate, and `slot_wait` while held there for a sign-in. States are waiting,
running, completed, failed, cancelled, interrupted and blocked.

`graph_submitted` retains the complete original graph. Subsequent
`graph_progress` records contain graph/node/run IDs, state/reason, `plan_wait`
or `slot_wait` while the node is held, and child terminal sequence without
repeating prompt bodies. Identical submit retries return the original admission
event; changed content under the same ID conflicts. Read current state
separately.

Graph completion means its nodes completed; it does not certify tests or the
parent's final answer. Cancellation acceptance is not terminal cancellation:
display actual node states. Cancelling a graph targets its members/descendants,
not unrelated work or its parent. Disconnect changes nothing.

The parent waits for all descendant cleanup, including grandchildren of a
failed child. Terminal task-result adoption is pinned to the immutable terminal
event, so later graph/review events cannot deliver the same result again or
consume extra model turns.

Restart reconstructs links/status and never launches waiting work or repeats
effects. Interrupted/blocked evidence remains visible. Missing child/parent
links are errors. Admission failure abandons prepared work without launch;
coordination storage failure stops owned work rather than launching unrecorded
effects.

## Biv client

Methods: `SubmitGraph`, `Graphs`, `Graph`, `CancelGraph`. The typed boundary
validates IDs, dependencies, request binding and outcomes while preserving
complete original JSON and native/unknown fields.

```sh
biv graph submit --stdin PARENT_RUN < graph-request.json
biv graph list PARENT_RUN
biv graph status PARENT_RUN GRAPH_ID
biv graph cancel PARENT_RUN GRAPH_ID
```

The request file must contain an explicit `request_id`; an uncertain response
is retried with that same body and ID. CLI submission also accepts `--json`.
Graph history comes from the parent event stream and child histories, not a
client-owned second store.
