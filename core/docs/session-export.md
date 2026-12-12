# Session tree and export

## Tree

A workspace's session tree needs no tree route. Two existing reads give every
field, under the caller's existing run and workspace authority:

1. GET `/v1/runs`: every run the caller may read. Keep the runs whose
   `request.workspace` is the workspace and whose `parent_run_id` is empty
   (top-level conversation runs). Group them by `session_id`. The run with
   `session_index` 1 is the session's root (`root_run_id`; its ID equals the
   session ID), its `created_at` is the session's creation, and the latest
   `updated_at` among the session's runs is its last activity. A forked
   session's root carries `request.fork` (`run_id`, `sequence`); the source
   session is that source run's `session_id` in the same list. Forks of forks
   follow the same reference, up to the 16 levels [forks](forks.md) allow.
2. GET `/v1/sessions/labels?workspace=ABSOLUTE_PATH`: `label` and `revision`
   per session ([session labels](session-labels.md)); an unnamed session has an
   empty label and revision zero.

## Export

`runtime.session-export.v1`: GET `/v1/sessions/{id}/export?format=markdown`
or `format=jsonl` streams one top-level session's retained journals. It needs
the `read` grant and read authority over every run of the session, as the
run reads require: a client registered for another workspace is refused with
HTTP 403, and so is an unknown session. Another format is HTTP 400.

The export reads each run through the event sequence it had when the export
started, so it ends with the journals and never follows live work; a running
run is shown up to that event. Events stream in bounded batches as they are
read. If a journal cannot be read after the response has started, the
response is aborted rather than ended, so a truncated export never looks
complete.

- `jsonl`, for tools: the session's runs in session order, each run's journal
  events in sequence order, one JSON event per line exactly as
  GET `/v1/runs/{id}/events` returns it, each carrying its `run_id`.
- `markdown`, for a person: the session label (or ID), workspace, creation,
  last activity and fork source, then each run with its start time, route
  (provider / auth / model) and mode. Within a run: user messages (including
  applied instructions), assistant messages, tool calls with their arguments
  and tool results folded into `<details>` blocks, thinking folded the same
  way, shell results, route changes, label changes and the run's final state.
  Provider-native blocks such as signatures and encrypted reasoning are not
  rendered.

The export applies the engine's existing secret policy and adds no second
one. It reads only committed journal events, the same records attach returns:
credentials stay in the credential store and never enter a journal, private
terminal input leaves only value-free receipts ([secret inputs](secret-inputs.md)),
and provider and login errors are already sanitized when journaled. Images are
journaled as references, so both formats show an image's ID, media type, size
and dimensions, never its bytes. Ordinary tool output and command output are
exported as journaled, just as attach shows them.

The export does not include the inherited prefix of a fork's source; the fork
source is named instead. Export the source session to read it.

Over the connection protocol, `thread/export` returns the `jsonl` events by
default. `format: "readable"`
returns the `markdown` document instead, for a person to keep or share, with
two changes made only to that copy: the home folder is shortened to `~`
where it begins a path, and every value the engine's secret check finds (the
same check that keeps secrets out of remembered notes) is replaced by
`[secret]`. The result's `masked` field counts both. The journals and the
`jsonl` export are never masked.

## Import

`runtime.session-import.v1`: POST
`/v1/sessions/import?workspace=ABSOLUTE_PATH&request_id=ID&file=NAME` with a
`jsonl` export as the raw body creates a new session in that exact workspace.
It needs the `submit` grant for the workspace, the same grant as starting a
session with POST `/v1/runs`. Another workspace gets HTTP 403. The reply,
HTTP 201, is the new session's root run. `session_id` is the session to
continue with POST `/v1/runs`. `request.import` holds `file`, `sha256` (of
the body), `source_session_id` (when the file names one), `messages`,
`dropped_provider_state` and `omitted_images`. Clients show "imported from
`file`" from it. Repeating a request ID with the same file returns the same
session; with anything else it is HTTP 409.

The file is untrusted, and nothing in it runs:

- At most 16 MiB and 10,000 imported messages; past either limit, HTTP 400.
- Every line must be one engine event: a JSON object whose top-level fields
  all belong to the journal event schema, with a `kind`, a `run_id`, and
  sequences that start at 1 for each run and rise by one. A line that is not
  understood is refused with HTTP 400 and its line number; nothing is skipped
  silently. Message, instruction and withdrawal payloads are decoded strictly.
- Only the portable conversation is imported, as a route change carries it:
  user and assistant text, tool calls with their arguments, and tool results
  as text. A tool call left without a result gets the engine's usual
  "no durable result" answer.
- Provider-owned state (encrypted reasoning, signatures, native compaction) is
  dropped, never refused, and counted in `dropped_provider_state`. Run records
  with their routes, account bindings and grants, approvals, checkpoints,
  usage and every other event are read only to validate the file.
- Image bytes are not in an export. An image is named in its message's text
  and counted in `omitted_images`.
- Paths in the history stay text. The workspace is the one the request names.

The root run has already ended (`request.mode` `import`) and has no route,
account or grants. The session's next run selects its own route and account
and has its own grants, as a new session's first run does. Re-exporting an
imported session includes its root's messages.
