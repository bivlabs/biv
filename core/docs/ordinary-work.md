# Ordinary work and scoped observations

`runtime.unified-work.v1` lets a client require the ordinary execution contract.
It adds no request mode, task store or permission. Existing Work runs can use
their granted tools directly and delegate only when useful. Omitting `evidence`
does not request a workspace-wide baseline. Explicit Plan still disables file
and memory writes; its existing `investigation` option needs a real exec grant
and does not make arbitrary commands read-only.

## Inputs remain original records

Original requests and later steering remain in their committed journals.
There is no automatic copy into the smaller intent-document ledger. Explicit
`intent` references still select their exact admitted revisions.

Uncompressed conversation history already contains the exact inputs. After
compaction, the engine adds bounded original/current input references as an
`input_sources` context event. The actual reference message is included in the
saved checkpoint before the unchanged tail and in its byte/token recount.
Replay uses that checkpoint copy once; the context event is its diagnostic
record, not another input to append. It keeps the system/tool prefix stable instead
of forcing a new compaction merely because the current input changed.
This event's user-role message is engine reference data, not a new owner
utterance, approval or continuing assignment. Conversation recall and memory
source validation exclude it. A client should retain the event while keeping
the raw catalog out of its conversation display.

`read_input {run_id,sequence,sha256,offset_bytes?,limit_bytes?}` reads an eligible
original input or steering record. It checks the exact event digest before
returning raw-byte pages, default/maximum 64 KiB, with `source_ref`, `size`,
`offset_bytes`, `data_base64`, optional valid UTF-8 `text`, `next_offset_bytes`
and `eof`. The result retains provenance. This is direct access to an admitted
input, not a broad memory search, so it does not spend the recall-call budget.
Run limits still apply.

The source set is the current run and its admitted session/fork history prefix.
A child can read its own assigned inputs and its immediate root parent's
original input only when the actual delegation receipt proves the cutoff.
An arbitrary parent link does not open parent history. Future, unrelated,
cross-workspace, forgotten, redacted or quarantined sources remain unavailable.
Older messages provide context; the latest user direction determines the
current request without turning all earlier tasks into active promises.
Later corrections remain full original messages until the next checkpoint,
whose reference catalog is refreshed from those committed records.

## Native file changes

Ordinary native file writes without explicit run evidence or a goal record
`file_write_started` before creating directories or a temporary file. The
record's `file` carries `tool_call_id`, `path` and `before` metadata/hash;
null means absent. It reserves room for the terminal receipt first.

`file_write_finished` carries `started_sequence`, the observed `after` target
and `outcome`: `applied`, `not_applied` or `unknown`. The engine rechecks the
target before replacement and reads the actual result. Synchronization failure,
an unavailable/mismatched result or an unfinished start cannot become success
or permission to replay the write. `not_applied` refers to the target; it does
not claim that no parent directory was created.

These are target-only observations. Unrelated caches are not traversed.
The existing source-stream budget still bounds hashing a selected file.
Receipts are not backups and cannot be assembled into an earlier global
workspace snapshot. The existing scoped [file recovery](file-recovery.md)
still requires complete retained bytes. Ranged `read_file` provides the
current raw hash for ordinary `append_file`.

## A command's declared observation

When a run has no explicit `evidence`, `run_command` accepts optional `observe`:

```json
{
  "argv": ["./check-doc", "docs/ideas.md"],
  "observe": {
    "paths": ["check-doc", "docs/ideas.md"],
    "graph_plan": {
      "required_inputs": ["check-doc", "docs/ideas.md"],
      "artifact_paths": []
    },
    "basis_sequences": [18]
  }
}
```

The existing scope and inventory format is reused; this creates no graph.
`exclude`, `anchor_ceiling` and `template_sha256` are not accepted here.
Classification is declared from observed facts, not inferred from a directory
name or a size-limit error. Artifact declarations need current-run `read_file`
result references. Ranged reads include `result_sequence`, assigned atomically
with their committed result, and the raw source hash. Plain text results keep
their old bytes. A basis must remain a required source whose identity matches
the actual pre-command observation. It cannot mask a known read, write target
or literal command operand. The engine does not claim to infer all shell
dependencies or prove a build system's semantics.

`artifact_paths` means unrelated generated material audited separately, not the
command's inputs or intended source and destination operands. A new destination
is still observed as source, initially missing. For `cp route.txt night.txt`, use
`paths:["route.txt","night.txt"]`, `required_inputs:["route.txt"]` and
`artifact_paths:[]`. Do not classify `night.txt` as an artifact just because the
command creates it.

Streaming budgets accumulate all observed source bytes together and artifact
bytes separately. A cumulative-budget rejection reports the category, bytes
already consumed (`used`), the next file's size (`next`) and the category limit.
Compare `used + next` with that limit when interpreting the diagnosis.

An incomplete pre-observation starts no process. A structured
`command_observation_rejected` result identifies its committed rejection.
The optional `revises_sequence` cites that outstanding rejection for the same
argv, workspace and timeout. A different command starts a fresh observation
without `revises_sequence`; it cannot borrow another command's rejection.
Corrections cannot discard required inputs or reclassify them as
artifacts. Artifacts remain separately inventoried. A changed command is a
different check, not retroactive success of an earlier one.

A complete before-observation and reserved terminal space precede
`command_started`. `command_finished` uses the same declared plan and the
actual process result. Existing manifest and output-range readers apply.
The original complete call, including observe, remains bound to an action
approval; only the executor's local copy removes the observation argument.

Without observe, an authorized command still runs. Exit status and output
alone do not establish file equality or a source-bound check. Dropping a
rejected observation does not regain those claims. Explicit run Evidence
cannot be overridden, and existing formal Review/Accept requirements remain.

## Progress, children and interruption

Admission failures record their cause before any child or observed command
starts. Optional `fingerprint`, `repeated`, `blocked` and `control_sequence`
on the existing diagnostic shape preserve the condition across continuations
and restart. Generated IDs, prose, `repair:false` and budgets unrelated to an
evidence failure do not count as a changed condition.

After a first refusal and two equivalent stalled retries, the run fails with
`failure.category:"no_progress"` and an actionable explanation. A goal uses
its existing `progress.stop:"no_progress"` without spending extra repair
allowance. A real changed condition, an admitted result or authenticated
operator direction remains distinguishable from a cosmetic retry.

Simple `task_spawn` and `task_team` can use the existing `write_scope` member.
It requires write permission and no further delegation. It limits native
file tools, not commands, and does not enable parallel ordinary writers.
Existing task budgets, inherited grants and graph scheduling remain in force.

Ordinary cancellation durably pauses queued follow-up work before cancelling
the root, children and owned processes. Goal pause now closes admission and
effect gates and cancels all owned live runs, including read-only primaries.
New model reservations are refused after pause or run cancellation.
Acknowledgement means cancellation was requested; terminal receipts establish
settlement. Already committed effects remain visible and are not rolled back
or replayed. Only explicit resume reopens paused work.
