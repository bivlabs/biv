# Bounded memory reflection integration

Biv's stateless goal policy connects accepted work to one optional memory
reflection and one frozen memory write operation. This document describes the
policy and its core contract; a policy test is not evidence that the default
runtime was switched or that a provider was called.

The accepted task must remain separate from optional memory maintenance.
Biv now opts into `continue_to_finish` when proposing acceptance. Biv Core
records the exact acceptance/finish continuation and can validate and finish
that target without another policy decision when the decision budget or policy
process fails. Pause, stop, a changed intent, changed workspace evidence and an
explicit policy change remain effective. Re-pin clears the continuation.

The reflection path provides:

1. One explicitly identified, same-route reflection run after acceptance.
   It uses a fresh session, one model turn, zero retries/delegation, no tools,
   and no workspace or memory-write grant. The core rejects returned tool calls
   before invocation. Sources and target-note snapshots are frozen beforehand.
2. A single plain strict JSON object, `{"version":1,"changes":[...]}`, containing
   zero to eight memory changes. It has no Markdown fence, unknown or duplicate
   object keys, runtime `request_id` or `origin`. JSON is capped at 64 KiB and
   aggregate content at 16 KiB. Classification,
   unresolved state and expiry follow `memory-policy.md`. Every mutation,
   including retraction, has source metadata and a reason.
3. A frozen `remember` operation whose sources belong to the admitted evidence
   set and whose existing targets use the exact per-note revisions seen by
   reflection. A new target starts at revision zero. Unrelated note changes do
   not invalidate the batch; a changed target conflicts without silent rebasing.
4. Runtime-assigned `goal_policy` write provenance and stable per-item request
   identities. A previous committed item is recovered before testing permission
   for a new write. Revocation prevents remaining writes without hiding prior
   receipts.
5. Honest per-item and aggregate outcomes: applied, conflict/failed,
   not-attempted, partial, or unconfirmed storage outcome. A failed reflection
   or memory mutation is never reported successful, even when the already
   accepted task completes.
6. Restart recovery without repeated model execution or note revisions.
   Interrupted tool-free reflection is an auxiliary failure; ordinary interrupted
   Work keeps its reconciliation requirement. Memory outcomes survive the final
   finish result.

No separate scheduler, memory daemon, embedding service, permanent erasure or
sharing expansion is introduced. The existing selected scope, write grant,
goal budget and current provider/auth/model route remain the boundary.

The policy retains the exact acceptance event reference in a checkpoint before
reflection. It uses related GET-only inspection, including unresolved, expired
and retracted notes for correction without adding them to ordinary recall.
It keeps original entry JSON
for target hashes, and admits at most 16 target identities and 16 original
source identities. Current intent, accepted Work observations and selected
notes' original sources are the only evidence supplied. A target is omitted
when its sources would exceed the bound. The core resolves and freezes the
original records in a bundle capped at 128 KiB.

Reflection uses the existing provider/auth/model route with one turn, no
retries or delegation, at most 2,048 output tokens and 45 seconds. The proposal
must preserve target revisions and source hashes. `remember` pins the original
final assistant **event** digest, not a hash of its text. Even an empty proposal
goes through `remember` so the core can record `no_changes`.

Missing scope or write grant, unavailable data, insufficient run/model/decision
budget, or a near deadline skips optional work without an approval request.
Malformed output, failed reflection and partial or uncertain storage outcomes
lead to the original `finish`, never another reflection or a repair loop.
Ordinary Work failure still holds for operator direction. The core performs
the final target freshness check and may already have completed the task when
the policy next reads it.

Checkpoints remain at most 64 KiB. Each policy evaluation permits at most 128
core GETs with an aggregate 64 MiB response budget, plus the existing 2 MiB
policy input/output limit. Terminal core memory reports survive `LastResult`
being replaced by finish. Policy skip/failure reasons remain in the checkpoint
and are carried by `memory_state` / `memory_reason` into the core's final report.
Goal result reading excludes auxiliary reflection text from task proposals
and exposes the core's stored memory report, including failures, as top-level
`memory` while preserving the original activity JSON. When no core memory
operation was admitted, finish can still record a skipped disposition; the
checkpoint supplies it for older receipts without a core report.

Startup recovers committed write receipts before any resumed work, including
the gap before a memory result was recorded. Paused/stopped inspection cannot
write notes. An acceptance receipt is also recovered before checking whether
an explicit resume needs new budget. Core admission rechecks a revoked memory
grant before launching reflection.

With `runtime.memory-records.v1` the reflection replies with a version-2
proposal (`protocol.GoalMemoryInstructionsV2`) and `remember` sends
`changes: []`: the engine decides the reply on the same typed path as an
extraction, with the goal's grants, frozen targets and goal-owned
sources, and reports each item's `status`. Without the feature the reflection
stays version 1, and a version-2 reply is skipped rather than sent.

With `runtime.goal-aar.v1` the reflection is an after action review
(`protocol.GoalAARInstructions`, after TC 7-0.1). The reflect operation carries
`aar: true`; the reflection request names the review slot (`model_slot`
`review`, its route left to the engine) when the relay has one; and the engine
bounds it to 4,096 output tokens and 90 seconds, so the budget check reserves
90 seconds for it. The engine freezes the review's evidence (the intent, the
closing comparison, progress, check receipts, review findings, the user's
interjections and notes, run failures), and the reply carries `aar`
(`intended`, `happened`, `why`, `sustain_improve`) beside its typed changes;
the engine keeps it in `goal.memory.aar` with `goal.memory.counts`. Its
sustain and improve about Biv's own work become self lessons
([memory-policy.md](memory-policy.md), "Self lessons"), so the goal's self
lessons are its targets too, held ones first, within the 16 targets. Biv Core
lets a goal policy read workspace memory only, so the related search and these
targets are workspace records, and the review keeps its self lessons at
workspace scope. With `runtime.goal-aar-self-targets.v1` the engine adds the
goal's self lessons from every scope its memory scope covers to the targets
instead, and the review keeps them at user scope when that scope covers user.

An accepted relay reviews in place of the plain reflection. When the repair
budget runs out, the review runs on the active goal before the incomplete
hold, naming no source run (the engine takes the goal's newest ended run).
The hold follows its remember, or its end without one, for the original
reason and with the checkpoint as the plain hold would have left it
(`protocol.GoalAARHold`). Without the feature, a memory grant and scope, spare
budget or a reflection still to spend, the goal is held at once. A stopped or
paused goal takes no decision, so it never reviews.

Focused policy tests cover deterministic replay, strict parsing and byte bounds,
scope and grant rejection, original entry/event hashes, immutable revisions,
one reflection, empty proposals, optional failures and partial outcomes followed
by finish, and ordinary Work failures. Core/process integration and crash-gap
checks belong to the separate runtime fixture; no live provider is required
for these policy tests.
