# Work results and pending items

`runtime.work-disposition.v1` lets an ordinary work or planning request keep the
main model's own result description. A completed run and a reported completed
task remain different facts. These records do not grant permission, prove all
intent was met, or replace goal acceptance, actual effects or existing audits.

## Request and response

Opt in on the existing `POST /v1/runs` request:

```json
{"work_disposition":{"version":1}}
```

Omission preserves the old behavior. An explicit null, an unknown key or another
version is invalid. Both ordinary `work` and `plan` are eligible, including a
user-facing planning request. Goal templates/runs, review references, checks,
reflection, memory extraction and source-run workflow requests are ineligible.
Children do not inherit this option. A new ordinary request must opt in again.

The response remains **202 Accepted** with the existing `Run`. This is admission,
not evidence that the task is done.

Direct OpenAI API-key/OAuth and direct Anthropic API-key adapters can offer the
optional `pp_work_disposition_v1` item in the same response. It is not an
executable tool. Claude Code receives no such MCP item and retains its ordinary
answer and neutral run termination. There is no classifier call, format-repair
retry, fake tool result or metadata-only continuation.

The adapters separate reserved items before progress, tool execution or native
history. Plain text and refusals are preserved. A unique recoverable public
answer is retained even when its metadata is invalid; an existing public answer
wins over a conflicting candidate. A turn containing real or hosted tools keeps
its answer and effects but loses its result candidate. The next request contains
the public answer once, without the reserved ID or arguments. Existing opaque
reasoning and signatures are not rewritten.

## Final record

An eligible final response can add `audit.work_disposition` to the existing
`completion_audit` event. Consumers must also see the immediately following
`state` event with `run.state:"completed"`. An audit followed by interruption
does not establish a final result.

The object contains:

- `version:1`, `origin:"model"`;
- `final:{run_id,sequence,sha256}`, naming the actual final assistant event;
- `kind`: `completed`, `answered`, `deferred`, `partial` or `blocked`;
- `summary:{text,start,end}`, and optional `reason` in the same shape;
- non-null arrays `remaining`, `decisions` and `evidence`;
- optional `resolves:{item,statement}` and engine-derived `resolution` on a
  request that explicitly resumes a pending item.

Spans use zero-based Unicode code points, with an exclusive `end`. The engine
finds an exact, unique quote in the public answer; the model supplies no offsets
or hashes. Each remaining item is `{text:<span>,reason:<span>}`. Its immutable
array position is its item index. Completed/answered reports have no remaining
items; partial/deferred/blocked reports have at least one.

An event reference hashes the retained JSON event bytes, excluding the JSONL
newline. A source must be an actual applied input or a completed effect record
in the run or its authorized, ended descendant tree. Pasted/quoted input is not
a direct owner utterance. Question answers retain their question and actual
delivery. Provenance distinguishes an owner-screen declaration from a
controlling caller's answer; neither authenticates a human or changes grants.

Metadata validation never erases the public answer or changes the run's outcome.
New steering or an adopted child result discards the old candidate before a new
model turn. A candidate is never recovered from an earlier final-answer index.
Existing audit findings and problems remain visible beside the model's claim.

## Pending work

```text
GET /v1/work/pending?workspace=/canonical/project&limit=50&cursor=...
```

The workspace is required. The limit is 1–200, default 50. The optional opaque
cursor belongs to that workspace. The 200 response is:

```json
{"version":1,"observed_at":"2026-11-24T13:00:00Z","items":[]}
```

More results add `next_cursor`. Each item contains `ref`, `workspace`,
`session_id`, `kind`, `final`, the original remaining `item`, `resume_state`
(`idle` or `running`), and optional
`latest_attempt:{run_id,state,disposition_sequence?}`.

`ref` is `{run_id,receipt_sequence,receipt_sha256,item_index}`. It names the
original audit and exact remaining item. Lists derive from retained journals;
they are not an approval inbox or a second task store. Pages are current
observations, not a frozen multi-page snapshot. Inaccessible sources are omitted
without leaking identifiers or counts. Unreadable required records produce an
unavailable error rather than a falsely complete empty list.

Resume through a new explicit ordinary request:

```json
{
  "work_disposition":{
    "version":1,
    "resume":{
      "run_id":"original-run",
      "receipt_sequence":42,
      "receipt_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      "item_index":0
    }
  }
}
```

The existing request fields, new request ID and prompt are still required.
Resuming must use the original workspace and cannot be combined with a fork.
It carries no inherited grant, account, route change or automatic replay.
The original obligation and attempted work stay as read-only reference data,
separate from the new instruction. Applied edits are prior work, not instructions
to repeat them.

Admission alone never removes the original item. A successful identical retry
returns the same run before new-admission pending checks. Reusing its ID with
different content, including removing `work_disposition`, conflicts. Different
requests cannot concurrently admit another attempt for the same active item.

## Reported resolution

The original item is resolved in the derived view only when an explicit resume
has a unique `resolves_quote`, a valid completed/answered result with no remaining
items, a clean existing audit, and the following durable completed state. The
engine also inspects the original run, every attempt and their descendants
independently of the model's selected evidence.

`resolution` contains `state:"pending"|"reported_resolved"`, non-null `blockers`,
`repairs` and `through` arrays. Block codes are `evidence_incomplete`,
`descendant_unsettled`, `process_unsettled`, `file_effect_unresolved`,
`external_effect_unresolved`, `check_result_unresolved` and
`purpose_unconfirmed`.

Unknown or partial effects cannot disappear because the model omits their
references. Verified narrow file-state/check repairs are retained. Ordinary
read failures and proven pre-effect refusals do not permanently block later
success. A later command exit code alone does not prove an earlier external
effect was repaired. Newly applied controlling instructions or answers leave
the original purpose unconfirmed without guessing their meaning.

These conservative decisions affect reported resolution only. Ordinary
execution, the public answer and later successful work remain visible. Failed,
cancelled, interrupted, partial or unconfirmed attempts keep the original item.
Original records are never deleted or rewritten. Similar wording does not
deduplicate separate obligations.

## Authority, limits and compatibility

Creation, reads and retries retain existing workspace, source-run and memory
read checks. Resuming requires source read authority in addition to the normal
submission grants. Current authority is separate from the immutable request.
New C3 admissions use Engine admission -> authority Store -> run journal lock
order around the final durable append, including operator HTTP callers. The
guard releases before dispatch. Revocation first admits nothing; a commit first
remains admitted before revocation acknowledges. Existing initial-memory-control
failure behavior is unchanged. No authority descriptor or grant is added.

Disposition metadata is bounded to 64 KiB; reserved arguments total at most
4 MiB per response. Remaining items and decisions have at most 16 entries each;
selected evidence has at most 32. Resolution inspection is bounded to 128 runs,
8192 events, 32 MiB, and 64 blockers/repairs. Incomplete resolution evidence keeps
the item pending and does not terminate ordinary work.

The existing `{error,code?}` envelope remains. New malformed input/cursor errors
are 400, unavailable sources 503, an absent pending record 404, and changed,
non-final, busy, resolved or conflicting references 409. Current identity and
source permission failures remain 401/403. A missing optional model result is
not a new HTTP or run failure.

Older requests and journals are not retrospectively classified. Full JSONL
retains original event bytes and the validated result; reserved raw arguments
were never recorded. Human-readable exports do not expose internal result
payloads. Import/fork carries conversation without recreating old authority,
result verification or pending obligations. Clients must negotiate the feature
and never strip a refused resume reference for an automatic legacy retry.
