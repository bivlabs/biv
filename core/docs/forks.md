# Event-pinned conversation forks

A fork starts a normal new run in a new session, using a committed conversation
prefix from another run. It does not create a second runtime, clone a repository,
isolate workspace files, repeat old tools or modify the source journal.

## Submission

Add an optional `fork` reference to `POST /v1/runs`:

```json
{"fork":{"run_id":"SOURCE_RUN_ID","sequence":42}}
```

All ordinary submission fields, including the new prompt and explicit route,
are still required. `session_id` must be empty. The source must be a top-level
run in the same workspace, provider, auth mode and model. With
`allow_route_change` (`runtime.session-route-change.v1`) the branch may use
another provider, auth mode, model or signed-in account; provider-owned state
of other routes is then left out as the core contract describes. A source event cutoff
is inclusive and must already be committed; even a state-only event can be
selected. Source execution may still be active.

The new session ID equals its first run ID. Its original request persists the
reference. Later continuations use that branch session ID without another
`fork`; the core recovers the immutable base from session index one.

```sh
biv run --provider openai --auth api-key --model MODEL \
  --workspace /absolute/repository --fork-run SOURCE_RUN_ID \
  --fork-sequence 42 --prompt 'Try another approach' --detach
```

`biv-core run` accepts the same fork flags for runtime diagnostics. A fork does
not inherit write/exec/memory grants, approval policy, skills, server connections
or application instructions automatically: the new request's explicit values
govern execution. It is separate from `source_run_id`/`source_sequence`, which
cite a plan rather than reconstructing conversation history.

## Reconstruction and recovery

History contains the source session's earlier runs and only the source run
events through the cutoff. Later messages, instructions, results and source
session continuations are excluded. Forks of forks work up to 16 source
references. Repeated sessions, incomplete indexes, missing journals,
inconsistent routes and invalid checkpoints are errors, never empty-history
fallbacks.

Native provider messages, context prefixes and compaction checkpoints are
preserved. A cut through an unresolved tool call receives an error context
message saying the result and side effects are unknown; it does not repeat the
call or claim the original run has stopped. Queued instructions are carried
only if present at the selected boundary.

The source journals must remain available after restart. A first branch record
plus those immutable references is sufficient; no copied conversation store is
introduced. Delegated child runs clear `fork` and use their own task context.

Existing compaction rules still apply. Changing a prefix after native
compaction can require explicit `--compact`; a first fork may use that flag
despite having no existing session ID. Missing or corrupt ancestry is rejected
before a new model call. Identical submission retries resolve the existing
request receipt before consulting advancing ancestry.

## Comparing runs

`biv compare LEFT_RUN RIGHT_RUN` is a read-only client operation, not another
core execution. It first pins each run snapshot and then reads contiguous events
only through that sequence. It does not wait for running executions to finish
or cancel them when its observers close.

Each side returns the complete original run receipt, `through` sequence,
latest observed assistant `message`, latest `review` when present, and original
`usage` events. Unknown/native fields and large numbers stay intact. A running
or failed run remains running or failed in the comparison; an observed message
is not necessarily a final answer. Usage records are not a cost estimate.

Both runs must belong to the same workspace, but their routes need not match:
comparison does not reuse their native contexts. The read has a 30-second
budget. Gaps, truncated event streams, wrong IDs and cross-workspace comparisons
are rejected. Comparing shared-workspace runs does not establish filesystem
isolation or attribute all later edits to either run.
