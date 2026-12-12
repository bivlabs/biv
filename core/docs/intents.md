# Durable task intent

This is the first foundation for the remaining Biv work. It records intent;
it does not implement the complete autonomous goal controller or authenticate
an owner.

## Document and revision

A document may be recorded before any run or session exists:

```json
{
  "version": 1,
  "original": {"text": "The exact original input"},
  "caller": {"kind": "human"},
  "definition": {
    "objective": "The intended outcome",
    "scope": ["Included work"],
    "exclusions": ["Excluded work"],
    "constraints": ["A constraint"],
    "criteria": [{"id": "result", "text": "An observable completion condition"}]
  }
}
```

`definition` is optional during intake. `original.images` accepts the existing
image references; text or at least one image is required. `caller.kind` is
`human` or `agent`; an agent needs an `id`. Caller fields are declared metadata,
not authentication, a grant or proof of approval.

The original input, caller and workspace cannot be replaced by later definition
updates. Unknown document fields and native values remain in the complete JSON.
Original members must be retained exactly; rebuilding them from a lossy typed
projection is rejected. Every derived definition has an objective and 1..64
uniquely identified criteria. Scope, exclusions and constraints are each at most
64 nonempty entries. The whole document is at most 64 KiB.

## API

| Route | Result |
| --- | --- |
| POST `/v1/intents` | Durable original mutation receipt |
| GET `/v1/intents?workspace=ABSOLUTE_PATH` | Latest records for that exact workspace, sorted by ID |
| GET `/v1/intents/{id}?workspace=ABSOLUTE_PATH&revision=N` | Exact historical revision; zero or omitted revision reads latest |

Mutation:

```json
{
  "id": "task-identity",
  "workspace": "/absolute/project",
  "request_id": "one-mutation",
  "expected_revision": 0,
  "document": {
    "version": 1,
    "original": {"text": "The exact original input"},
    "caller": {"kind": "human"}
  }
}
```

The ID is caller-supplied and stable. Revision zero creates it. A later mutation
must name the current revision; a stale change returns HTTP 409. The same intent
ID/request ID/body returns its original receipt, including after restart.
Reusing an ID with different content conflicts. JSON whitespace is compacted;
unknown numbers are not converted through floating-point values.

The receipt contains `sequence` (ledger cursor), `revision` (this intent),
`time`, `sha256`, and the complete `change`. The digest covers compact document
bytes. Missing ID/revision or another workspace returns 404; malformed input is
400. There is no delete operation.

The private `intents.jsonl` ledger is append-only, bounded to 64 MiB and 1,024
intent IDs. A truncated uncommitted final line is discarded on restart;
corrupt committed records fail opening. An ambiguous write/sync failure stops
further use of that store until reopening.

## Run binding

Run requests optionally include:

```json
{"intent": {"id": "task-identity", "revision": 1, "sha256": "EXACT_RECEIPT_SHA256"}}
```

The placeholder above must be replaced with the receipt's lowercase digest.
Admission checks the workspace, revision and digest before launching work.
The first run state event atomically records both the run and complete `intent`
receipt; there is no separate metadata-write crash window. Delegated children
inherit the parent's exact intent reference without increasing permissions.

The model receives the admitted document as reference data. Newer definitions
do not replace it. Direct submissions may explicitly reference a historical
revision; a later autonomous goal admission policy must separately prevent
obsolete queued work from advancing under a changed active goal.

Binding intent is not plan agreement, an action approval, successful
verification or acceptance. Existing requests without intent remain valid.

## Biv surface

- `biv intent change --json JSON` or `--stdin`.
- `biv intent inspect --workspace PATH` observes only that folder's root entries.
- `biv intent list --workspace PATH`.
- `biv intent get --workspace PATH --revision N ID`.
- `biv run|plan ... --intent ID --intent-revision N --intent-sha256 SHA`.

The client preserves full original receipts, validates their scope/digest and
binds mutation replies to the exact submitted change. Its
`IntentRecord.WithDefinition` retains unknown original members while changing
only the derived definition. TUI integration is a following part of this slice.

## Workspace entry and draft selection

`GET /v1/workspaces/inspect?workspace=ABSOLUTE_PATH` returns `workspace`,
`kind` (`empty` or `existing`), `entries`, `files`, `directories`, `other`,
`complete`, `limit` and `captured_at`. Counting entries reads no file contents,
does not recurse and does not follow child symlinks. It counts at most 1,024
direct entries. `complete: false` reports a lower count, not a repository-wide
file total. A failure remains an error, not a guessed new-project state.
`instructions` names the first instruction file that every run in that folder
adds, whole or in part, to its instructions. `instruction_files`, omitted when
there is none, says how runs use each one, in the order the model receives
them: a list of `{path, status, size, limit, reason}`, with `path` relative to
the workspace (`../AGENTS.md` for a file above it) and `status` `loaded`,
`partial` or `skipped`. A run reads one folder at a time, from the root of the
git work tree that holds the workspace (the nearest folder with a `.git` entry;
the workspace alone outside one) down to the workspace, never a folder above
that root. Each folder gives `AGENTS.md`, or else `CLAUDE.md` or
`.claude/CLAUDE.md` followed by `CLAUDE.local.md`. Another of those files is
`skipped` with `reason` `shadowed` and `used_by`, the path of the file used
instead (relative to the workspace like `path`), unless it is the file used: a
link or hard
link to it, or a file of at most 1 KiB whose every non-blank line imports the
folder's `AGENTS.md` (`@AGENTS.md`, `@./AGENTS.md`, or `@../AGENTS.md` from
`.claude/`); that one is read once and not listed. The home folder's
`.claude/CLAUDE.md` is another tool's user-wide file and is never read or
listed. `size` is given for a regular file inside the workspace or, above it,
inside the work tree. Each file gives the model at most 64 KiB and all of them
at most 128 KiB, spent from the workspace outward, so its own files keep their
room. A file over its share is `partial`, with `limit` its share and `reason`
`too_large` (64 KiB) or `total_limit` (less was left): the model gets its
start, cut at a line boundary with an open code block closed, and a notice
naming the lines shown and the bytes left out. For a file in the workspace the
notice gives the `read_file` line and offset to read the rest from. A file
above the workspace is out of the tools' reach, so its notice says so, to
follow the rules shown, and to say in the reply that part of the file was not
read when the work may depend on it. A file with nothing left of the total is
`skipped` with `reason` `total_limit`. A link leading outside the workspace
(from a file in it) or outside the work tree (from a file above it), a
directory or other non-regular file, and a file that cannot be read are
`skipped` (`reason` `outside_link`, `not_regular` or `unreadable`); links that
stay inside are followed. `@path` import lines are not loaded yet; a notice
names the ones a file holds. No instruction file stops a run. For this report
the inspection resolves links and checks each file's type, size and read
permission; it reads no contents but a file of at most 1 KiB that may only
import `AGENTS.md`, the same way a run does. `instructions_problem` is no longer
sent; observations admitted by earlier versions keep the value they recorded.

Drafts now preserve an exact intent selection under their existing CAS.
Setting `intent` selects a pin; `clear_intent: true` unpins; omission preserves
it. A draft-bound queue admission checks text, images and that exact pin.
See [draft storage](drafts-editor.md).
