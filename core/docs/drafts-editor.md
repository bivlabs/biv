# Drafts and core-owned editing

Composer text and external editor processes belong to Biv Core. Biv only
chooses a scope and command, displays records, and connects terminal input/output.
No model call or new permission grant is created by saving or editing a draft.

## Draft storage

A draft key is a clean absolute `workspace` plus optional `session_id`; an empty
session selects the explicit new-session draft. These scopes never alias.
The workspace may be temporarily absent; restoring text does not require reading
project files.

- `GET /v1/drafts?workspace=...&session_id=...` returns `workspace`, `session_id`,
  exact UTF-8 `text`, `images`, `intent`, `revision` and `updated_at`. A never-saved key has revision
  zero, empty text and no update time.
- `PUT /v1/drafts` accepts the key, `request_id`, `expected_revision` and `text`.
  HTTP 200 returns a receipt with key, request ID, new revision and timestamp.
  A revision mismatch or reused request ID with different contents is HTTP 409.
  Empty text clears text while retaining its revision.

Optional `images` replaces the explicit attachment list; omission preserves it.
Optional `intent` selects an exact stored `{id, revision, sha256}` in the draft's
workspace; omission preserves it. `clear_intent: true` explicitly unpins, and
cannot accompany a new reference. The selected revision is never replaced with
the newest intent merely because it changed elsewhere. A new core always emits
`intent`, including `null`; an older core's missing member remains distinguishable.
Text edits and external-editor imports preserve an omitted intent selection.

Text is limited to 1 MiB; at most 128 drafts can contain text, images or a selected
intent. Clearing all three frees an active slot. Current-state files are private, atomically replaced and
synced in the profile's `drafts` directory. They contain no old-text history.
Up to 32 recent receipt digests per scope support identical retries; an older
request still cannot overwrite a newer revision. A cleared scope retains small
revision/receipt metadata to prevent stale resurrection.

Clients must keep an in-flight save's key, ID, revision, text, images and intent change immutable.
Later edits wait for its acknowledgement, then use the next revision. A conflict
does not authorize silently replacing another client's draft. Saving is distinct
from submitting a task.

## Explicit external editing

`POST /v1/editors` accepts:

```json
{
  "workspace": "/absolute/workspace",
  "session_id": "SESSION",
  "request_id": "edit-1",
  "expected_revision": 3,
  "argv": ["vi"],
  "cols": 80,
  "rows": 24,
  "timeout_seconds": 3600
}
```

The user explicitly chooses the argv. The core appends one absolute private
draft filename as its final argument, without shell concatenation. This is a
trusted local command, not a filesystem sandbox. The workspace must exist.
Argv is limited to 128 arguments/64 KiB, dimensions to 1..500 columns and
1..200 rows, lifetime to 1..86400 seconds.

The core prepares the text and metadata before launching a core-owned PTY.
HTTP 202 returns an editor record with `id`, `created_at`, original `request`,
optional `process`, optional candidate `text`/`content_sha256`/`candidate_error`,
optional `saved` receipt and `discarded`. The draft store remains unchanged
while the editor modifies its separate candidate.

- `GET /v1/editors?workspace=...&session_id=...` lists pending candidates in that
  exact scope, oldest first, without copying their full text.
- `GET /v1/editors/{id}` returns the current process and, once terminal, the
  bounded candidate text and SHA-256. An invalid/binary/oversized candidate is
  reported explicitly, never partially imported.
- `POST /v1/editors/{id}/finish` takes `request_id`, `expected_revision` and
  `content_sha256`. The process must be terminal and the candidate hash must
  match. The draft CAS must also match. HTTP 200 returns `editor_id`, the
  finish request ID and the resulting `draft` receipt.
- `DELETE /v1/editors/{id}` discards a candidate. A running editor must first be
  explicitly cancelled through its process endpoint.

There may be at most 32 pending editor candidates per draft scope. Saving or
discarding one frees its slot. Saved/retired metadata remains for idempotent
recovery. A normal successful editor exit and a draft save are separate facts;
nonzero exit does not claim success. The client may offer an explicit import
of a valid failed editor's candidate, without relabelling that process.

Identical starts return the existing process, including after restart. If the
process-ID acknowledgement was lost, discovery resolves the already-recorded
process rather than treating it as a disposable prepared file. Core restart
marks active processes interrupted; it does not replay editor keystrokes,
resize effects or commands. A save conflict retains both the newer draft and
the separate candidate. Clearing a composer does not cancel or discard another
pending editor.

## PTY transport

Existing process endpoints carry raw base64 bytes and ordered journal events.
`POST /v1/processes/{id}/resize` accepts `request_id`, `cols`, `rows`; its receipt
identifies durable `resize_queued`. `resized` confirms the effect;
`resize_failed` or an interrupted unknown effect is never replayed automatically.
Initial dimensions stay in `process.request`; current dimensions are
`process.cols` and `process.rows`.

PTY output uses `stream: "pty"` and the existing 1 MiB retained-output limit.
Input has a 64 KiB per-request and 1 MiB per-process limit. PTY `eof: true` is
rejected because closing the master would also destroy output; send an explicit
Ctrl-D byte when that is the intended terminal input.

The Biv terminal bridge uses no subprocess. It temporarily sets the local
terminal raw, streams existing API records, forwards explicit input and resize,
then restores the original mode and leaves the original stdin open. Ctrl-]
detaches without cancelling the core process. A fresh interactive attachment
replays from cursor zero to reconstruct its screen. Unknown input/resize
requests retain their original bodies and IDs; they are not silently resent as
new input. Truncated output stops interactive attachment rather than allowing
blind keystrokes.

The PTY allocator and local raw-terminal bridge currently support macOS.
Ordinary pipe sessions keep their previous behavior.
