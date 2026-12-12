# Closing intent comparison

Closing Plan assesses an ended execution against its exact admitted original
intent and recorded completion criteria. It is a new read-only core run,
followed by a derived report. It neither records acceptance nor decides an
owner approval.

## Submit and read

Select an exact ended subject prefix from its run receipt:

```sh
biv plan --provider openai --auth oauth --model MODEL \
  --workspace /absolute/workspace \
  --compare-run SUBJECT_RUN --compare-through SUBJECT_SEQUENCE \
  --request-id closing-plan-1
biv intent compare COMPARISON_RUN
```

The provider, authentication route, model and normal run limits are explicit.
Preparation does not select another account, start a provider call, or acquire
write/exec grants. A new prompt, images or `--from-plan` cannot replace the
subject's original task. The intent must already have a definition.

The client prepares `Request.instructions` with its comparison policy and
`Request.prompt` with the original document, exact intent reference, subject
prefix and observation index. `source_run_id` and `source_sequence` bind the
subject through the existing core contract. `observe_workspace` is false:
closing comparison does not repeat the entry interview.

The index includes successful and unsuccessful observations, their original
event SHA-256, and explicitly truncated excerpts of at most 1,024 bytes.
There are at most 512 indexed observations. The full originals remain in the
core journal. Insufficient excerpts must produce `not_verifiable`, not an
invented success. Preparation of the same request and prefix is deterministic;
retain that exact request ID and cutoff for a retry.

## Model block

The final assistant reply contains one `biv-comparison` JSON block:

```json
{
  "version": 1,
  "intent": {"id": "intent-id", "revision": 1, "sha256": "exact recorded SHA-256"},
  "subject": {"run_id": "subject-run", "sequence": 42},
  "criteria": [
    {
      "id": "criterion-id",
      "verdict": "met",
      "reason": "Why the actual observation demonstrates the requested behavior",
      "evidence": [{"run_id": "subject-run", "sequence": 37}]
    }
  ]
}
```

The digest in an actual block is 64 lowercase hexadecimal characters. This
example names the field's role rather than claiming a real receipt.

Verdicts are `met`, `not_met`, `not_verifiable`. Every recorded criterion must
appear exactly once. The block permits no approval or execution fields, is
bounded to 64 KiB, and allows at most 16 evidence references per criterion.

The user-facing reply uses the original user's language and starts with the
requested outcomes and their evidence. Passing commands do not substitute for
observed behavior: a contradicted promise is `not_met`, and a promise without
sufficient observations is `not_verifiable`. A local mock never proves a real
external effect. Weak agreed checks can coexist with met criteria when
independent observations prove them; their weakness remains a quality finding.

When a missing observation requires authority or a user decision outside the
current task, the reply may put an existing `biv-relay` block before the
comparison block with `{"version":1,"action":"hold","reason":"..."}`. It names
the missing observation and decision, never approval. The goal policy validates
the comparison first and holds without spending a repair. An unchanged resume
stays held; new input follows the existing note-consultation path. A hold
contradicting a fully acceptable comparison is rejected. Comparisons recorded
without this optional block keep the existing repair path.

The default comparison view wraps each original promise and its reason.
Technical IDs, source references and the full quality table remain in the
detailed record (Ctrl+O). Summary counts keep user criteria separate from quality
findings, so a weak-check finding does not inflate the number of user promises.

## Validation and meaning

The comparison reader uses only the latest assistant text from a completed
comparison run. It does not fall back to an earlier well-formed reply after a
later malformed one. It binds the report to the run's admitted intent and
source prefix, reads the subject's original admission event, and checks all
criterion IDs against that original definition.

Evidence references must be inside the named subject prefix, or name one of the
engine checks that the bound review carried; such a check is read from its own
run and counts as successful only when its finished command passed. Any other
run is refused. A `met` claim
requires a successful actual tool result or a complete source/browser receipt.
An assistant claim, unexecuted tool call, failed result or partial source
cannot satisfy that condition. Citing a partial source's later non-error tool
reply does not bypass the source's incomplete state. Repeated tool-call IDs
are associated with their own most recent call, not an earlier success.

This validation checks source identity, coverage and observable result status;
it does not turn the model's semantic judgment into an independent proof.
The reason explains the relation between evidence and criterion. Automatic
acceptance separately checks the current review target and its policy.

The returned report retains the original comparison run/reply, subject,
intent receipt and cited events, including unknown native JSON fields.
`all_met` is derived, not accepted from the model. It is false for a failed,
cancelled or interrupted subject even if some earlier observations passed.
An unfinished subject prefix and an unsuccessful comparison run are rejected.

No comparison-reading command submits work, changes the original intent,
records acceptance, grants permissions or advances a queue. The core stores
ordinary original messages; Biv owns the block format and derived view.
