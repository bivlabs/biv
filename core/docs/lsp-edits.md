# Selected LSP text edits

Language-server queries are read-only. Rename, code actions, formatting and
completion return proposals. Neither native commands nor unsolicited
`workspace/applyEdit` can change files. The core applies only an explicitly
selected, recorded text diff using its owner run's existing write grant.

## Query and capture

`POST /v1/lsp/{id}/query` accepts the existing position fields plus:

| Method | Additional fields |
| --- | --- |
| `rename` | Required `new_name`, at most 256 UTF-8 bytes |
| `code_action` | Optional paired `end_line`/`end_character`; `only` kinds |
| `formatting` | Position `0:0`; `tab_size` defaults to 4, `insert_spaces` to true |
| `completion` | Position at which to obtain plain-text choices |

Advanced queries may include `documents`, explicit relative paths captured and
synchronized before the request. The source is always included; duplicates
are removed from capture. At most 64 files and 4 MiB of original text are
captured, with the existing 1 MiB per-file bound. Targets absent from that set
remain unsupported: include their relative paths and query again. No returned
URI is dereferenced to expand the set.

Results retain the query, before-text, document versions, before/after hashes,
native JSON-RPC message and payload. Every captured document must remain
current. At most 128 candidates are normalized. Each applicable candidate has
an index, title, files, complete bounded diff and SHA-256. A candidate is at
most 32 existing files; each replacement is at most 1 MiB, and all candidate
preview bodies together are bounded to 4 MiB. The existing 128 KiB diff budget
must fit completely.

Versioned `documentChanges` takes precedence over `changes`. Explicit document
versions must match; unversioned edits are bound to the local pre-query capture.
Ranges use exact UTF-16 boundaries. Overlaps and duplicate insertion positions
are rejected. Selected plain completion edits include their non-overlapping
additional text edits. Without a text edit, plain insert text is inserted at the
requested position and displayed in the diff before approval.

Resource creation/moves/deletion, command-bearing actions/completions, snippets,
annotations, insert/replace variants, completion defaults and resolve-only
actions remain visible with an explicit unsupported reason. The core never
silently executes or approximates those effects. Original native payloads remain
available even when normalization rejects a candidate.

## Durable review and exact decision

`POST /v1/runs/{id}/lsp-reviews` accepts:

```json
{
  "request_id": "stable-review-id",
  "server_id": "EXPLICIT_SERVER_ID",
  "query": {
    "method": "rename",
    "path": "main.go",
    "line": 2,
    "character": 4,
    "include_declaration": false,
    "new_name": "NewName",
    "documents": ["other.go"]
  }
}
```

The server must be running in that run's workspace. The core records the
complete `lsp_edit_reviewed` event and returns HTTP 201. A failed query that
produced evidence remains a recorded review with `reply.error`; it is not
applicable. Identical review retries return the original record, without
querying again. Reusing the request ID with different fields conflicts.

`POST /v1/runs/{id}/lsp-decisions` requires `request_id`, `review_sequence`,
`candidate_index`, exact candidate `sha256`, and `decision` (`approve`/`deny`).
It is a local API decision, not authenticated human identity.

Denial records no file effect and grants nothing. Approval requires Work and
the owning request's `allow_write`, an ended owner/descendant set, and no active
overlapping core workspace writer/process. Next-run UI grants do not satisfy
this check. The recorded candidate, server identity, captured document versions
and bytes are checked again; the query gate stays held through the effect.

The core durably records `lsp_edit_started` with state `attempted` before
writing. Every selected file's base is checked before the first replacement,
then again immediately before each file. Replacements preserve existing modes,
use same-directory temporary files, and sync the file and directory.
This is atomic per file, **not a multi-file transaction or an OS sandbox**.
External edits and edit/revert races cannot be excluded. A later failure reports
applied, rejected, unverified and not-started files; it never rolls back over
other work.

Changed open documents are synchronized back to the language server before
the query gate is released, including after a partial effect. Otherwise the
next cross-file query could analyse stale open-document text. Synchronization
failure makes that server unavailable and is recorded separately as
`synchronization_error`, without pretending already-applied files were undone.

`lsp_edit_finished` records `applied`, `denied`, `failed`, `partial` or
`unverified`. An `attempted` event without a finish is an unverified outcome,
not proof that anything is still executing. Identical decision retries return
the latest original receipt. A crash never replays the file effect. A different
decision for an already decided candidate conflicts; inspect files and prepare
a new review. Old proposals cannot be newly applied after the ephemeral server
is lost, but their receipts remain readable.

These events share the run's 32 MiB evidence budget and reserve outcome space
before starting an effect.

## Biv

Headless commands are `lsp query`, `lsp review` and `lsp decide`; use `-h` on
each subcommand for exact flags. They retain original JSON. Failed, partial,
unverified or attempt-only decisions return a nonzero exit code after printing
the receipt. A synchronization error also returns nonzero while preserving the
actual file outcome.

In `/lsp`, open a server and use `q`. Examples: `formatting main.go`,
`rename main.go 2 4 NewName`, `completion complete.go 2 20`, or a complete
query JSON object for additional documents/options. An advanced query creates
a durable review for the displayed run. Enter opens one candidate's diff;
`a`/`d` prepares approval/denial and `y` confirms the frozen target. `n` or
Escape keeps reviewing. `o` exposes the complete original record.

`h` reads recorded reviews and receipts from a pinned run-event prefix, including
after reopening the client. Uncertain operations retry the same ID/body through
`/reconnect`; leaving prints exact recovery commands. Receipt success is checked
against the selected paths and replacement hashes. Ordinary drafts, focus and
other run targets are not repurposed by a late receipt.
