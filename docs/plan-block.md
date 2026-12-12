# Structured Plan proposals

Biv owns the builder's plan format. Biv Core still records ordinary model
messages and runs; it does not interpret a Biv-specific plan or approve it.

Plan application instructions ask for exactly one fenced `biv-plan` block
at the end of the final reply when the message asks for something to be made,
changed or fixed. A message that only asks for an explanation or information is
answered without a plan block. The block:

````text
```biv-plan
{"version":1,"steps":[
  {"id":"inspect","title":"Inspect the existing behavior","verification":false},
  {"id":"change","title":"Implement the agreed change","verification":false},
  {"id":"check","title":"Run the focused checks","verification":true}
]}
```
````

For relay plans, the existing intent criteria are promises about outcomes the
user can observe, written in the user's language. Implementation chores and
check commands remain separate. Exact technical requirements stay exact;
small tasks do not acquire generic criteria. Once pinned, criterion IDs and
wording survive planning, repair and reporting unchanged.

The expanded plan shows `done when` before its steps. Check commands are
available with Ctrl+O; the default view shows their count. Previously recorded
relay instruction forms still select the same contract.

This is the schema example, not a recorded model response. Version must be 1,
with 1..64 ordered steps and unique IDs of 1..80 ASCII letters, digits,
underscores or hyphens. Titles must be nonempty single-line text, without
control characters, at most 256 UTF-8 bytes. The encoded block is at most 64 KiB.
`verification` identifies a proposed checking step; omitted means false. It
never means a check already passed. Unknown fields, duplicate blocks/IDs,
unfinished blocks, unsupported versions and invalid content are rejected.

## Real read-only query

```sh
biv plan "$COMPLETED_RECCE_RUN"
```

The TUI can call `client.Plan(ctx, id)` directly. The method:

1. Reads the actual run snapshot and requires a completed Plan run.
2. Consumes its entire event history from cursor 0 and checks the terminal
   sequence. A partial stream cannot provide a complete-plan receipt.
3. Selects the latest canonical assistant message, not streamed fragments,
   tool output or an older valid-looking draft. A final tool-call message is
   not a completed proposal.
4. Parses and validates the single plan block.
5. Returns `{run, source, plan}`: the complete original run receipt and source
   event plus the derived plan. Unknown/native JSON and large integers in the
   source remain intact.

This uses existing GET endpoints only. It does not write storage, submit Work,
alter permissions or approve anything. A final reply with no plan block at all
produces `protocol.ErrNoPlan`: the run has no proposal to build. It also
satisfies `errors.Is(err, protocol.ErrPlan)`. A present but unfinished,
duplicated or invalid block, a run that is not a completed Plan and a final
tool-call message produce plain `protocol.ErrPlan`. Neither prints plan JSON on
stdout; incomplete source history is a protocol error. The raw run and reply
remain available through normal status/attach in every case.

`ErrNoPlan` says only that the reply has no plan block. Plan-mode runs that
never carry one (intent comparison, goal intake, goal repair research) return
it too, so a view decides from the run's origin whether to call it an answer.

A completed run is not necessarily a valid plan. Prompt instructions ask for a
format; they do not guarantee that every provider response follows it.

## First-screen semantics

The screen can show the proposed ordered steps and mark which are verification
steps. It can show the proposal's originating run and exact source event.
It must not derive `step 2/4`, per-step running/completed states or a percentage
from prose or step order: no runtime step-progress event exists yet.

The agreed first-screen fallback is the static proposal plus whole-run state.
Plan agreement remains a separate user interaction and does not mutate the
proposal into an action-approval receipt. Work requires a new explicit request
with its own grants. A future generic runtime plan-update mechanism would still
represent reported progress, not independent proof that verification succeeded.

## Explicit Work from a plan

```sh
biv run --from-plan "$RECCE_RUN" \
  --provider anthropic --auth api-key --model "$MODEL" \
  --workspace "$WORKSPACE" --prompt 'Implement only the agreed parser change.' \
  --allow-write
```

`client.SubmitFromPlan(ctx, request, sourceID)` is the equivalent TUI operation.
It requires a valid Work request, reads the completed Plan plan, and rejects
a different workspace before submission. The caller must choose workspace,
provider, auth, model, session and grants independently; no source setting or
permission is inherited. The task prompt is still required.

The client leaves that prompt as written and submits once with
`source_run_id`, `source_sequence` and `source_context: true`. The sequence is
the canonical **plan message's** sequence, not the source run's final sequence.
The core stores this generic event reference in the request, validates its
existence/workspace and, because of `source_context`
(`runtime.source-context.v1`), renders the referenced answer for the model as
reference data, without learning Biv plan syntax. Biv's instructions name
that answer as the plan. Earlier releases appended the plan JSON to the
prompt after `PlanReferenceHeader`; views still strip that suffix from old runs.

Use the stored fields to reconstruct a Work's source after reopening it.
Because the core fields are generic provenance, label a reference as a plan
only after `Plan(source_run_id)` succeeds and its source sequence matches the
stored value. Otherwise show an unavailable/generic source, not an invented
plan association. Older runs without these fields remain valid.

`--from-plan` is not available for `plan`, does not approve a plan and does not
enable write/exec/memory grants. Missing or invalid plans, mismatched workspaces
and oversized final prompts fail without a Work submission. Reusing the same
request ID and unchanged task/options/plan produces the same request; changing
the source is not a retry of that request. This requires a Biv Core runtime
that accepts the additive source fields; they are never silently dropped.

This link was checked with independent Biv Core and Biv race/shuffle
suites, vet and builds, plus literal v1 JSON through the real Unix HTTP server.
Tests cover restart preservation, idempotency conflicts, invalid/cross-workspace
sources, non-inherited child references, unchanged caller choices, full-precision
source sequences and rejection without Work submission. No live provider
request was needed for this metadata/client-boundary increment.

## Example

[A recorded plan value](examples/plan-block.json) shows the shape of a parsed
plan. It is only the `plan` subtree, not a full PlanReceipt; the opaque
provider signature stays in the private journal and the full query response.
