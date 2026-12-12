# Workspace evidence, review and acceptance

The core records bounded filesystem observations and actual command outcomes.
Biv owns scope selection, check classification and the operator interaction.
This is not a version-control system, an isolated checkout, or a test runner.

## Opt-in submission

Add `evidence` to a v1 run request:

```json
{"evidence":{"paths":["src","go.mod","go.sum"],"exclude":["src/generated"]}}
```

Omit it to retain existing behavior. `paths` has 1..32 literal clean local
slash-separated paths; `exclude` has at most 32. Each path is at most 1024 bytes.
`.` includes the workspace root. Exclusions cover that literal path and its
subtree. There are no globs, implicit `.git` exclusions or gitignore rules.
The scope is an observation choice, not a file-access permission boundary.
Existing user changes are part of the baseline, not automatically agent changes.

Before the first model or tool action, the core records `workspace_baseline`.
An incomplete baseline fails the run before those actions. Old runs cannot
acquire a retroactive baseline. A delegated child does not inherit evidence;
the root observes resulting workspace changes but does not claim child checks.

Each observation contains `scope`, canonical `workspace`, `captured_at`,
`complete`, `sha256`, `entries` and `problems`. Entries have `path`, `kind`
(`file`, `directory`, `missing`), `mode`, `size`, optional `sha256`, and optional
base64 `content`. Explicitly selected missing paths are recorded. Directory size
is zero; mode is Go's `os.FileMode` representation. File bytes are retained only
for the baseline and review target. Command observations store metadata/hashes.

Limits: 256 entries, 1 MiB per file, 4 MiB total contents, 128 KiB combined diff,
32 MiB of evidence records per run. A command reserves 8 MiB plus its serialized
command identity for its end record before launch. Symlinks, unsupported nodes, unreadable/changing entries and
exceeded limits make observations incomplete; incomplete observations have no
complete-state hash. Use an explicit smaller scope in a large repository.

## Actual commands

Evidence-enabled `run_command` emits `command_started` before launch and
`command_finished` after execution. Both contain `command.receipt` and
`command.before`; the latter also contains `started_sequence` and `after`.
Start-record failure prevents launch. A command is executed exactly once.

The receipt records tool-call ID, argv, actual cwd, resolved executable when
known, timestamps, outcome, nullable exit code, retained raw output as base64,
dropped-byte count and output state. Outcomes are `started`, `exited`,
`launch_failed`, `cancelled`, `timed_out`, `interrupted`; output states are
`complete`, `truncated`, `unavailable`. An exit code exists only for an observed
process exit. Retained partial/invalid-UTF-8 output survives cancellation.
Combined stdout/stderr retains at most 64 KiB. An incomplete pipe drain can
retain bytes while the complete output is unavailable.

Legacy tool text is unchanged. The core does not infer that a command was a test
from its name, output or the model's final reply. `process_start` is not a
`command_finished` check; active persistent processes block review.

## Review API

`POST /v1/runs/{id}/reviews`:

```json
{"request_id":"review-1","checks":[{"run_id":"RUN","sequence":42}]}
```

The run and its descendants must be terminal, with no known active writer or
persistent process in an overlapping workspace. Each of at most 64 distinct
selected references must name this run's `command_finished` event. No selection
is implicit; an empty list is valid.

HTTP 201 returns the complete new `review_created` event. `review` contains
`request_id`, `baseline_sequence`, `target`, `diff` and `checks`. Diff includes
`changes`, `incomplete`, `truncated`, and optional problems. Each change reports
path, added/modified/deleted kind, before/after metadata, type/mode/content flags,
binary status, bounded unified text and completeness flags. Renames are not
inferred. Incomplete missing data is not presented as a deletion.

Each selected check includes its reference, actual receipt and one binding:

- `same_observed_state`: complete before, after and target observations match.
- `changed_during_command`: complete before and after observations differ.
- `stale`: before and after match, but the review target differs.
- `unknown`: required observation evidence is incomplete or absent.

A zero exit code and a current binding are separate facts. Even identical
observations cannot rule out A-to-B-to-A edits during a command, changes to
excluded files, external dependencies or other unobserved processes.

## Explicit acceptance

`POST /v1/runs/{id}/acceptances`:

```json
{"request_id":"accept-1","review_sequence":73}
```

The core checks the idle conditions again and takes a fresh metadata observation.
The reviewed target must be complete and still match; otherwise HTTP 409 requires
a new review. HTTP 201 returns `acceptance_recorded`, whose `acceptance` contains
the request ID, review sequence, target hash, `source: "local_api"` and
`human_identity: "unverified"`. Any local process with socket access can call
this API. It is an operator/API action receipt, not authenticated-human proof.
It grants no permissions and does not assert that selected checks passed.
The record describes that historical target, not future edits.

Review and acceptance do not change execution state or its `updated_at`.
`completed` still only means the model/tool loop completed. Reusing an identical
request ID returns the original event, including after restart; changing the
selected checks/review under that ID is HTTP 409. Clients must reuse the same
ID/body after an uncertain response, never automatically accept a new target.

Both operations append to the existing event journal. A terminal event stream
has already reached EOF, so clients explicitly replay from their last applied
cursor after a receipt and on reopening. They must not skip intervening events
by advancing directly to the POST receipt sequence. Unknown event fields and
native JSON survive replay without being reconstructed from typed projections.
