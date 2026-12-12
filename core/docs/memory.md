# Scoped user memory

Biv Core owns a private revisioned reference store in the selected profile's
database, `storage/<generation>/state.sqlite`, which it shares with the
engine's other local stores. The database and its SQLite side files have mode
0600 and must belong to the account that runs Biv Core, so only that account
can read them. Memory there is not encrypted, and it is apart from the
encrypted credential vault. Nothing is imported from another application or
profile. `memory.jsonl` in the profile is the earlier form of this store:
`biv-core storage migrate` imports it into the database, and the engine refuses
to start on a profile that still has it without a database.

## Scope, custody and concurrency

A note's identity is `(scope, workspace, id)`. `user` means this profile and has
no workspace. `workspace` means one cleaned absolute path, matching run request
normalization; different symlink aliases are not merged. IDs and request IDs
use 1..80 ASCII letters, digits, underscores or hyphens.

Every mutation requires a request ID and `expected_revision`. Zero creates a
new note; later updates must supply its current revision. Revisions are global
monotonic ledger sequence numbers, not per-note counters. Concurrent stale
writes fail with HTTP 409 rather than overwriting one another. Identical
retransmissions return the original receipt, even after later updates/restarts;
changed content under the same request ID conflicts.

Operator requests share one idempotency namespace. Agent requests are namespaced
by run ID. Retrying an agent request from a different tool call returns the
original tool attribution. Provenance is assigned by the runtime:

- `operator`: the private local administration API, not proof of a human.
- `agent`: exact originating run and tool-call IDs. Model arguments cannot
  supply or elevate provenance, workspace identity or grants.
- `goal_policy`: exact goal, frozen memory operation, reflection run and
  installed policy digest. The core assigns these fields.

### Scope of new model-derived records

New general typed additions belong to the extraction workspace, including
explicit proposals that name `user`. The existing identity I1/I2 path is the
named exception; its owner-source and bounded-edit checks remain in force.
The existing workspace-only handoff contract remains strict.
The engine chooses the effective key before asking for its write grant, assigns
that workspace's project identity, and accepts only sources from that workspace.
An explicit preference, boundary or agreement still needs its original source
checks. `explicit` proves quoted owner input; it does not independently prove
applicability to every project.

An untyped model addition, through `memory_update` or a version-1 goal reflection,
has no structured proof of global applicability. A new `user` target with
revision zero is therefore prepared as a workspace target. The actual workspace
grant must already exist: a user-only grant cannot authorize this write. A scope
argument, explicit kind, quoted original intent or profile flag does not grant
global scope. Incompatible metadata, including a user-only profile on a local
target, is refused rather than silently stripped. Explicit operator
administration keeps its existing scope and provenance contract.

New model revisions and merges of existing general `user` records are refused
with `global_application_required`, including updates that would activate a
presumption or self lesson through additional observations. Identity I1/I2,
explicit operator management, owner forget/restore, reads and narrowing
retractions retain their existing contracts.
A committed old receipt is matched before new-write checks and keeps its
original key. A new local receipt compares the
complete canonical change and retains the original tool attribution on retry.
Goal restart recovers that committed key without repeating the write.
Memory-off, recall-only and source exclusions still block new learning.
No existing user record is moved, reclassified, deleted or quarantined. These
writer boundaries do not confirm shared applicability or complete a review of
legacy user records.

Retraction appends a tombstone and removes the note from default searches and
future projections. `get` still returns its revision/retracted state; `history`
retains prior content. A later CAS update can explicitly restore it. Retraction
is not erasure of the audit ledger, past prompts or provider-side context;
the owner's full erasure is described in
[forgetting and full erasure](#forgetting-and-full-erasure).
Memory text, including claims of approval, never grants execution authority.

The ledger is bounded to 64 MiB and 1,024 distinct note identities, including
tombstones. Content is valid UTF-8, nonempty for writes, at most 64 KiB; NUL is
rejected. Bounds fail explicitly, without silent eviction. A damaged stored
record or a gap in the revisions prevents startup. Writes are acknowledged
after their database transaction is committed to disk. An ambiguous write
error makes this store unavailable until restart rather than inviting an
unsafe in-process retry.

### Applicability decision records

An applicability decision is an exclusive version-1 `applicability` row in the
same ledger sequence. It is not a note and cannot be read through ordinary
memory search or get. Its request IDs have their own namespace. A durable
append stores both the decision and its replay receipt; no user note is copied.

The row keeps the family ID, action, management workspace/session, expected
revision, preview and request digests, expiry bound, and immutable original
note/source references. Source quotes are represented only by hashes. Content,
detail and preview tokens are not stored in the decision. A withdrawal retains
the original basis. A replay returns its original decision even when a later
withdrawal is current; callers must read current state separately.

Erasure preserves these text-free rows and their receipt indexes while masking
the original notes. A retained receipt cannot restore erased text. Mixed
note/control/applicability rows, unsupported versions, invalid sequences and
repeated committed receipts prevent startup. Existing note/control formats and
the ledger's durability and capacity limits keep their meaning.

## Managing common applicability

`runtime.memory-applicability.v1` adds GET/POST `/v1/memory/applicability`.
All successful reads, decisions and identical retries return HTTP 200. The
caller must be a live owner-scope, non-operator, non-goal client with `read`,
`memory.user.read` and access to a real existing top-level management
conversation. Mutations also need `control` and `memory.user.write`. Each
original note and source has a separate read check. These roles and memory
contents never grant execution authority.

GET requires `workspace` and `session_id`. No selector lists current states;
`id` explicitly reviews one family; `local_uid` plus `local_revision` previews
one explicit local note in that workspace. Selectors are mutually exclusive.
`limit` defaults to 50 (1..200); the opaque `cursor` binds the principal,
context, filter and last ID, without promising snapshot isolation. GET writes
no durable state and never creates a run or conversation.

The response is `{version:1,items:[],next_cursor?}`. Each item contains
`id,revision,state,scope:"user",digest,allowed_actions`. Full previews also have
`basis,type,text,project_count` and optional `subject,side,expires_at`. `text`
is complete original Content. `basis` is `two_projects` or `owner_declaration`;
`project_count` is exactly 2 or 1 for the fixed basis, not all observations.
Optional `reason` is `basis_changed`, `basis_unavailable`, `source_excluded` or
`expired`. An actionable preview carries `token` and `token_expires_at`.
Read-only callers get empty actions and no token. Unreadable pending candidates
are absent. Existing decisions with unreadable sources are opaque: they omit
text/type/basis/count/subject/side/expiry and may still offer withdrawal.

Automatic candidates require equal type, subject, side and exact UTF-8 Content
in two independent workspace preferences or self lessons. Active notes and
notes held only for insufficient aggregation qualify. Unresolved, expired,
unknown-expiry, erased, retracted or excluded evidence does not. Project IDs,
canonical roots, directory identity and existing execution ancestry are checked.
Aliases, nested roots, copied sources and shared or unknown ancestry never count
twice. Fresh direct owner input keeps its source eligibility rules; an older
ancestor's off mode is separate from whether two sources share that ancestor.
This does not prove that two checkout copies are different business projects.
An explicit local preference, boundary or agreement can instead be declared
once from its exact UID/revision and original owner span. Identity retains I1/I2.

POST requires exactly `version:1,workspace,session_id,id,expected_revision,digest,
token,action,request_id,owner_input:{}`. Unknown, duplicate, missing and null
fields are rejected. A new two-project preview offers `confirm`/`dismiss`;
an explicit local preview offers `declare`; an active or held decision offers
`withdraw`. Re-enabling held/dismissed/withdrawn decisions requires an explicit
new review or local declaration. Listing, reconnection and extra evidence do
not reactivate them. Confirm/declare require the management conversation to be
on with a user/all ceiling; dismiss/withdraw also work in off or recall-only.

The five-minute preview binds this boot/profile, principal, management context,
exact displayed data, revision, actions and fixed original references. The
opaque token contains no text or quotes and is never logged or stored. Commit
rechecks its original basis without selecting replacement evidence. Counters,
source order/additions and eviction from the current eight-source window do not
invalidate an unchanged basis. Content/Detail/type/kind/identity changes,
retraction, forgetting, contradiction, erasure, unresolved state and source
exclusions do. A restored last value or source off/on does not revive consent.
The approved expiry cap never extends when aggregation clears the local TTL.

Receipts contain `version,id,scope,action,state,request_id,expected_revision,
revision,digest,time`, with no text, token or source metadata. Current access
is checked before replay; original receipt matching precedes token expiry,
restart and source freshness. Withdraw receipts need no original-body read.
An identical request returns its original state even after withdrawal; GET
again for current state. Changed values under the same request ID conflict.

Errors use `{error,code}` with prefix `memory_applicability_`:
`invalid` (400), `forbidden` (403), `session_not_found`/`not_found` (404),
`stale`/`request_conflict`/`learning_disabled`/`limit` (409), and
`unavailable`/`write_unconfirmed` (503). Authentication retains existing 401
errors. Reconcile unconfirmed writes with the same request ID; never retry
automatically with a fresh ID.

### Receiving confirmed common references

A valid decision contributes only its exact Content and type, with subject/side
for a self lesson, as transient reference data. Original paths, project names,
detail, source quotes and note keys are not included. Owner work and owner goal
leads use the existing type/caller/recency selection; agent work/goals and every
child automatically receive only boundaries and agreements. Explicit common
consent can enable an otherwise eligible held local preference/self lesson
without changing its local state or aggregation counters. Existing explicit
briefing of real notes remains separate; family IDs are never note keys.

The receiving request still needs user/all scope and its MemoryTypes selection.
Live on/recall-only permit reading; off suppresses it. Source controls and fixed
approval expiry remain authoritative. Ranking and recency use the latest
substantively unchanged note bookkeeping after the fixed proof is validated.
Common references consume the ordinary pinned bundle's remaining type and
record budgets, as well as the actual generation byte/token budget. Inactive
candidates and decisions contribute no IDs, counts, text or exclusions to
ordinary recall or search. Extraction, reflection and AAR receive no automatic
common references.

The block is assembled at the actual model-call boundary after queue admission,
including retries. Counting includes it; native compaction excludes it. It is
never copied into durable prefixes, bundles, checkpoints or extraction input.
The generation `model_request.common_memory_sha256` describes the exact admitted
rendered reference set. The canonical empty-set digest is distinct from an
absent legacy observation, which is unknown. Counting and compaction never
replace the last generation digest, and history replay respects continuation
and fork cuts.

When a changed set or unknown legacy context requires reconstruction, the core
ends a live provider run before the next Complete, rebuilds the original
conversation and tool results in portable form without native resume state,
and checks the resulting input budget again. The existing context-state-drop
checkpoint uses `memory_applicability_changed`; no provider rejection is invented.
Generated source projections are not duplicated beside their original messages.
The same generation attempt, refresh and stall-retry state survives this internal
rebuild. Tool effects are not replayed. Existing conversation text remains; this
is not a guarantee that a provider erased previously received information.

## Conversation controls

`runtime.memory-controls.v1` adds a durable control keyed by the exact
`(workspace, session_id)`. `on` allows recall and new learning within existing
grants; `recall-only` allows recall but no new learning; `off` allows neither.
The admitted `memory_scope` stays a ceiling, including while off. A mode never
grants write, billing, execution or access to another conversation.

GET `/v1/memory/controls?workspace=...&session_id=...` returns
`{workspace,session_id,mode,memory_scope,revision,time?,observed}`.
A conversation whose control was never set reports `on`, revision 0, `observed:"default"`,
without writing a policy row. POST on the same route accepts
`{request_id,expected_revision,workspace,session_id,mode}` and returns those
state fields plus the request identity and expected revision. Only an operator
or owner-scope client with `control` and the applicable memory write grants can
change it. Reads retain workspace, session and memory read authorization.
Revisions are global ledger positions; CAS compares the latest control revision.
An identical retry returns the original receipt even after another change.
Fetch GET separately for current state.

An initial run may set `memory_mode`. Omission preserves legacy `on` behavior.
Explicit off/recall-only plus `allow_memory_write` is invalid. A continuation
cannot change its control by submitting a different mode. Children use the root
conversation's live control. Fresh goal steps inherit restrictions from their
proven source or previous lead, preserving the frozen policy request and grant
ceiling. They keep independent conversation controls; a goal is not a global
control alias. Missing legacy lineage suppresses optional memory context.

POST `/v1/memory/sources/eligibility` accepts
`{workspace,session_id,sources:[{run_id,sequence}]}`. Submit 1..2048 distinct
original references per batch; clients split larger normal histories into
batches. The response contains workspace, session, mode, `control_revision`
and ordered source rows with `status` (`eligible`, `excluded`, `unknown`) and
an optional reason. This metadata-only preflight is not a reservation.

Automatic extraction sets `memory_extraction:{session_id,sources}` on a new,
tool-less, one-turn Plan request with no other context or grants. Admission
and every queued/retried model call recheck the actual source set. Disabled
learning returns 409 `memory_learning_disabled`; excluded or unknown sources
return 409 `memory_source_ineligible`. Ordinary unmarked legacy Plan remains
ordinary work: only typed extraction promises no new extraction call.
All later adoption paths, including legacy proposals and goal reflections,
still reject excluded origins. Committed receipt replay remains unchanged.
An optional goal reflection blocked by these controls reports `skipped` with
the explicit reason and a consumable result. Preparation preserves the exact
policy checkpoint without reserving a run or model call; ordinary work can
continue, and an already accepted completion stays accepted. Unrelated
reflection errors retain their existing failure behavior.

Disabling learning permanently excludes prior unprocessed conversation
sources and input received while disabled. Turning on never backfills them.
Controls serialize with source append and adoption. Pending prompts retain
their exact request identity and digest. Generated restatements follow source,
task, goal, fork and compaction lineage. Imports retain conversation text but
cannot prove learning permission, so their originals and generated derivatives
are unknown. Fresh direct owner input after re-enabling can be a new source.
Existing adopted notes, raw journals and manual forget/restore/erase operations
remain intact; erasure preserves policy rows and their exclusion receipts.

The engine filters its own reference context at actual model admission,
including after waiting and before retrying. It never edits opaque application
instructions or ordinary user text. Previously delivered provider context
cannot be retracted. A client sends typed `memory_gate:{"point":"plan_agreement"}`
on the agreed first request instead of prefetched gate text. Other policy gate
points keep their prior restriction. All scoped policy-owned goals, including
old templates without that marker, use owner-note restatement at the next model boundary from existing GoalNote
revisions. `memory_gate.gate.note_revision` deduplicates it; off records
`suppressed:"memory_off"` without a reference message. The actual note is unchanged.
Old clients may still add their own plaintext context; the engine does not
rewrite it. C1 clients never prefetch and steer that reference text.

New `context_prefix` records carry a core-owned optional
`memory:{start,end,sha256}` byte span. Replay verifies its bounds, UTF-8
boundaries and digest; an invalid present proof is corruption, not a legacy
record. This metadata alone does not change the model prefix or trigger
compaction. Native compaction keeps the original prefix and tool ceiling:
on/recall-only retain it exactly, and off removes only the proven memory span
and memory tools. The compaction observation hashes the actual filtered input.
For an old prefix with no proof, off retains the original prefix-owning run's
application instructions, admitted pinned intent and old tool ceiling. It
omits unverifiable auxiliary context; it neither rereads current workspace
instructions nor substitutes a continuation's new instructions or grants.
This is a bounded legacy limitation, not a claim that only memory bytes were
removed. Handoff summaries omit core-marked reference messages before
serialization; ordinary conversation text and checkpoint source hashes remain
unchanged.

Control records are an exclusive versioned variant of the same memory ledger
in the profile's database, subject to the existing durability, size and
corruption rules. Never delete or rewrite control rows: a damaged row or a gap
in the ledger's revisions stops startup.

## Operator CLI and v1 API

```sh
biv-core memory put --scope user --request-id preference-1 \
  --content 'Prefer short release summaries.' release-style
biv-core memory get --scope user release-style
biv-core memory put --scope user --request-id preference-2 \
  --expected-revision 1 --stdin release-style
biv-core memory search --scope all --workspace "$PWD" --query release
biv-core memory history --scope user release-style
# Substitute the current revision from get; do not assume it is 2.
biv-core memory retract --scope user --request-id preference-3 \
  --expected-revision "$REVISION" release-style
biv-core memory list --scope user --include-retracted
```

The CLI prints full JSON receipts. `--stdin` avoids putting note content in
process arguments. Scope defaults to user; workspace/all uses `--workspace`
(current directory by default). There is no background memory daemon.
An opted-in accepted goal can perform the bounded reflection described below.

- GET `/v1/memory?scope=user|workspace|all&workspace=...&q=...`
  returns `{revision,entries}`. `include_retracted=true` includes tombstones.
- GET `/v1/memory/{id}?scope=...&workspace=...` returns an entry.
- GET `/v1/memory/{id}/history?scope=...&workspace=...` returns original records.
- POST `/v1/memory` accepts `scope`, optional `workspace`, `id`, `request_id`,
  `expected_revision`, `content`, optional `retract` and `metadata`. Retractions require empty
  content. Unknown fields, including supplied provenance, are rejected.

User-scope API requests omit workspace; workspace/all require a clean absolute
path. `all` is only a search/projection selector, never a note scope. Search is
case-insensitive substring matching over IDs and content, not semantic retrieval.
The socket trusts the local owner, as do the other administration endpoints.

## Original sources, correction and expiry

Optional `metadata` adds:

- `kind`: `explicit`, `observed` or `inferred`; source classification, not
  authenticated identity or proof of factual correctness.
- `state`: `active` or `unresolved`. Unresolved alternatives remain in history
  but are excluded from ordinary recall.
- `reason`: a nonempty explanation of at most 2,048 bytes.
- `sources`: one to eight exact references, each with an absolute source
  `workspace`, `sha256` and optional original `quote` (at most 4,096 bytes).
  A source selects either `run_id` plus `sequence`, or `intent_id` plus
  `revision`. Run hashes cover the original event JSON; intent hashes are the
  original intent document digest.
- Optional `profile: true`: an explicit user-scoped statement eligible for
  the small profile portion of related recall.
- Optional `expires_at`: an absolute timestamp. At that instant the record is
  excluded from ordinary recall, without rewriting its history.

The engine checks source existence, workspace, digest and any supplied quote
before admission. `explicit` requires a quoted original intent whose caller
was declared human. Generated run messages are not automatically promoted to
direct human statements. Agent tools can cite only their admitted intent and
execution lineage; the existing memory scope/write grants still apply.

Corrections and retractions use the existing CAS revision. A sourced note
cannot be updated without source metadata. Original record JSON, including
unknown/native members, survives history reads and restart. Retraction never
erases a source. The operator API offers no permanent deletion or cross-scope
move; the owner's full erasure masks text and keeps every record.
Legacy records without metadata keep their existing behavior and are not
assigned invented source claims.

GET adds `recall_status`: `eligible`, `unresolved`, `expired`, `retracted` or
`source_unavailable`. Search/projection return `excluded` references with
reasons. `include_inactive=true` allows inspection of unresolved/expired notes;
`include_retracted=true` includes tombstones. These flags do not make excluded
notes ordinary model context.

GET `/v1/memory/{id}/sources/{index}?scope=...&workspace=...&revision=N`
returns the complete original intent record or run event. The index is
zero-based; revision zero selects the current note. Biv's client first pins
the selected note revision and checks that the returned source matches it, so
a concurrent correction cannot substitute another source.

Biv provides `memory list|get|history|source|change`. `memory change --stdin`
accepts the complete CAS change; reading a source or history does not mutate
memory. The independently built client/core fixture verifies exact source
recovery, native number preservation, contradiction and expiry exclusion,
correction ancestry and stale-update refusal.

## Typed records and proposal decisions

`runtime.memory-records.v1` widens this same ledger with typed records. Nothing
moves to a new store, and untyped notes keep every rule above. A typed record is
one of nine types: `intent`, `boundary`, `agreement`, `preference`,
`decision`, `fact`, `lesson`, `handoff` and `identity`. Its ID is its name,
`<type>-<topic>` in lowercase ASCII (`boundary-photos-files`). The identity
stays `(scope, workspace, id)`, so a name is unique per scope and project.

```json
{
  "scope": "user",
  "id": "boundary-photos-files",
  "content": "Don't delete the Photos files",
  "metadata": {
    "v": 1, "type": "boundary", "uid": "m-7f3k9q2xw4hd8c5tna6b",
    "kind": "explicit", "state": "active", "reason": "Stated by the owner as a standing rule",
    "sources": [{"workspace": "/Users/owner/project", "run_id": "R7K2QX", "sequence": 3,
      "sha256": "9c1e…", "quote": "Don't delete the Photos files", "start": 6, "end": 35, "speaker": "owner"}]
  }
}
```

Fields the engine fills, never a model or client:

- `uid`: a location-independent identifier assigned once and kept by every
  revision, merge and retraction.
- `project`: `p-…` for workspace records. The first typed record in a
  workspace binds one project ID; later records reuse it. User records have none.
- `sources[].workspace`, `sha256`, `quote`, `speaker`: the engine slices the
  quote from the span (`start`, `end`, in Unicode code points) the proposal
  points at. `speaker` is `owner` only for commander input (below); otherwise
  `user`, `pasted`, `agent`, `tool` or `external` (results of `read_source`,
  `search_web`, `read_page`, the `browser_*` page tools and the routes' hosted
  `web_search`, `WebSearch` and `WebFetch`, whose `web_search` result keeps
  the text of the answer each citation covers; `observe_html` renders a
  workspace file and counts as `tool`). An `agent` reply span that
  repeats such a result from earlier in the same run, at least 20 characters
  after whitespace is collapsed, keeps speaker `agent` but counts as external
  for the hold; a shorter span is a phrase any page may contain.
- `count` (agreements): the number of distinct owner source events across all
  revisions of the records involved, and the latest of them.
- `supersedes`, `review_due_at` (facts: 90 days after the decision),
  `expires_at` (resolved, see below), `expiry_unknown`.

`kind` is still `explicit`, `observed` or `inferred`. `state` is `active`,
`held` or `unresolved`. Held and unresolved records stay out of ordinary
recall. `content` is one English sentence of at most 800 bytes; `detail` is at
most 4 KiB. A source may also name a goal note (`goal_id`, `note` = the note's
control revision).

Recovery-review goal sources expose only the public event projection with
`recovery_review_ref:{review_id,control_revision}`. Source lookup and AAR
preparation derive both text and SHA-256 from those same bytes; private file,
child and recovery bindings cannot enter a lower-scope source or learning input.
All pre-existing goal-event source bytes and hashes remain unchanged. Full
recovery proof requires the dedicated, reauthorized review endpoint.

Typed metadata is accepted only from the decision path below. POST `/v1/memory`
and `memory_update` reject it, and cannot overwrite a typed record with an
untyped change. Old records, including untyped notes with sources, load and
read as before.

### Commander input

Three inputs can be a direct utterance: a top-level run's prompt (including a
queued follow-up), an instruction to a running run (an interjection during a
relay) and a goal `note` control. Each accepts `owner_input`:

```json
{"owner_input": {"pasted": [{"start": 40, "end": 112}]}}
```

The server admits `owner_input` only from the owner's interactive client, an
owner-scope (`["/"]`) registration; any other client and the operator token get
403. Goal templates never carry it, and child and goal runs never mark their
prompt. The engine records an `owner` mark on the prompt `message` event, on
`instruction_queued`/`instruction_applied`, or on the goal note. The mark lists
pasted spans: the declared ones plus fenced code blocks and `>` quoted lines
the engine finds itself. A quote that overlaps a pasted span has speaker
`pasted`, which is never a direct utterance.

### POST /v1/memory/proposals

The proposing side runs one tool-less extraction run: completed, `plan`,
`max_turns` 1, no write, exec, memory scope, browser, research or skills, and no
tool call in its journal. Its final reply is a version-2 proposal. The client
then asks the engine to decide it:

```json
{"run_id": "R9EXTR"}
```

The engine reads that run's reply itself; the client never sends the proposal.
A reply with up to eight changes (a third, not shown, quoted a token):

```json
{"version": 2, "changes": [
  {"op": "add", "type": "boundary", "name": "boundary-photos-files", "scope": "user",
   "expected_revision": 0, "kind": "explicit", "content": "Don't delete the Photos files",
   "reason": "Stated by the owner as a standing rule",
   "sources": [{"run_id": "R7K2QX", "sequence": 3, "start": 6, "end": 35}]},
  {"op": "add", "type": "boundary", "name": "boundary-no-deploy", "scope": "workspace",
   "expected_revision": 0, "kind": "explicit", "content": "Don't deploy until next week",
   "until": "until next week", "reason": "Deployment is paused",
   "sources": [{"run_id": "R7K2QX", "sequence": 9, "start": 0, "end": 28}]}
]}
```

`op` is `add`, `revise`, `retract` or `merge` (with `merge`: other names and
their expected revisions). Optional: `detail`, `until` (a relative limit as
quoted), `expires_at`, `unresolved`, and `sources[].external` (only makes a
source stricter). Workspace records belong to the extraction run's workspace.
The response decides each change:

```json
{"run_id": "R9EXTR", "items": [
  {"index": 0, "op": "add", "key": {"scope": "user", "id": "boundary-photos-files"},
   "status": "adopted", "entry": {"revision": 41, "…": "…"}},
  {"index": 1, "op": "add", "key": {"scope": "workspace", "workspace": "/Users/owner/project", "id": "boundary-no-deploy"},
   "status": "adopted", "entry": {"revision": 42, "metadata": {"expires_at": "2026-11-30T15:00:00Z", "…": "…"}}},
  {"index": 2, "op": "add", "key": {"scope": "workspace", "workspace": "/Users/owner/project", "id": "decision-deploy-command"},
   "status": "rejected", "reason": "secret_in_quote", "rule": "C5",
   "detail": "point at a span without the secret value"}
]}
```

`status` is `adopted`, `held`, `unresolved` or `rejected`; a rejection names
its `reason` and a short rule code in `rule`. Writes use the ledger's compare-and-set:
a stale `expected_revision` is `revision_conflict`. Retrying the same run
returns the committed records (request IDs `extract-N`), never a second write.
Each change needs the caller's memory write grant for its scope and read access
to every source.

Rule codes in `rule`. Journals store them, so they never change; a rejection
outside these rules has an empty `rule`.

| Code | Rule |
| --- | --- |
| `B2` | An erased record is final; nothing writes it again. |
| `B3` | Explicit records, and every intent, boundary and agreement, quote owner-marked input. |
| `C1` | A project record cites only sources from its own workspace. |
| `C2` | A typed record is named `<type>-<topic>` in lowercase ASCII; the name is unique and its type never changes. |
| `C3` | A quote is sliced from a span inside its source, and a boundary's text equals its quote. |
| `C4` | No instruction-shaped record text or non-owner quote, no pasted text as an owner quote, no hidden format characters. |
| `C5` | Secret values are never stored, in the text or in a quote. |
| `C6` | A forgotten record or forgotten text is never recorded again. |
| `C9` | A time limit is a quoted relative `until` or an `expires_at`, never a relative date in the text. |
| `C11` | Contradicted evidence of a retracted presumption or self lesson never creates another presumption or self lesson. |
| `C14` | Engine-filled fields come only from the engine, and an extraction never cites its own run. |
| `C15` | A change cites one to eight sources; a merge names one to seven other records, each once. |
| `C17` | Record text is English; the owner's words stay in the quote. |
| `M4` | A handoff is an observed project record. |
| `I1` | Identity is explicit, user-scoped, owner-span backed, and decided only through the owner's proposal client; it cannot merge. |
| `I2` | Identity changes at most two sentences; its first add needs the client's identity baseline. |
| `S1` | Only a lesson carries subject `self` and side `sustain` or `improve`, together. |
| `S2` | Self lessons cite owner spans, command receipts, run failures or independent review verdicts. |
| `A1` | Omit an invalid AAR and record its failed check; still decide the proposed changes. Valid AARs have four bounded English sections without secrets or hidden characters. |
| `D-M7` | Background learning (an extraction run, a goal's typed reflection) never replaces, withdraws or merges a note on the memory list; a revision of one is kept unresolved. |

The engine's checks:

- Model output naming an engine-filled field (`uid`, `project`, `speaker`,
  `quote`, `sha256`, `workspace`, `count`, `state`, `v`, …) is
  `engine_only_field`. An extraction cannot cite its own run.
- `explicit` needs an owner-speaker quote; intents, boundaries and agreements
  are always explicit. A pasted span is `pasted_quote`.
- A boundary's `content` equals its quote. A span outside the source text
  is refused.
- A rule learned from repeated corrections (reason `Limit set by the user`)
  takes the owner's newest quote among its sources as its `content`, verbatim,
  and keeps the model's English sentence as its `detail`. Forgetting,
  restoring or erasing a source moves `content` to the newest quote left, or
  masks it when none is left. A rule stored with the older reason (`The owner
  corrected how Biv works`) keeps its English `content` until a new correction.
- `content` (except a boundary's, or such a rule's quote) must not be
  instruction-shaped, contain Korean or Japanese/Chinese text, or a relative
  date. Quotes from any non-owner source must not be instruction-shaped.
  Hidden format characters are refused everywhere.
- Secret-shaped text in `content`, `detail`, `reason` or a quote is refused,
  even when the owner asked to remember it.
- `until` must appear in a quote; the engine resolves it from when that source
  was said, in the engine's local time zone: today, tomorrow, this/next
  week (Monday start), this/next month, N days, N weeks, in English or Korean.
  "Until" a period includes the whole period. An unresolvable limit leaves a
  boundary or agreement `active` with `expiry_unknown`; other types are held.
  Boundaries and agreements are never held.
- A handoff is an observed project record that expires 14 days after the
  decision.
- `inferred` records start `held`. A fact citing an external source (web, an
  agent reply span copied from a web result of its run, or marked `external`)
  starts `held`. Other replies of a run that read the web are not held.
- A revision or merge without owner words over a record that has them becomes
  `unresolved`, never a silent override.
- A change from background learning (a conversation's extraction run, request
  IDs `memory-extract-…`, and a goal's typed reflection) never replaces,
  withdraws or merges a note on the memory list (every typed record but
  handoffs and self lessons, identity included): a `revise` of one is kept as
  an unresolved newer revision, and a `retract` or a `merge` that names one is
  `background_note_change` (`D-M7`). A presumption keeps its own path:
  inferred evidence or the owner's words revise a held one, the owner's words
  revise one in use, and fresh owner words that contradict it retract either.
- A merge becomes a new revision of the oldest record (its uid survives); the
  others are retracted with `Merged into <uid>`. Sources are deduplicated,
  owner words first then newest, at most eight; older ones remain in history.
  The agreement count is recounted from source events.

An accepted goal's reflection (or an active goal's AAR) is the same path: when its reply is a
version-2 proposal, the goal's `remember` operation restates no changes
(`changes` empty), and the engine decides the reply with the goal origin, the
goal's grants and frozen targets, and only goal-owned sources. Each item reports
`status`. Version-1 reflection proposals keep their existing behavior.

A bad `aar` is omitted from `goal.memory.aar`; the changes are still decided
normally. `goal.memory.aar_error` records
`{"rule":"A1","section":"intended","check":"cjk"}`. `section` is the first
failing section in order: `intended`, `happened`, `why`, `sustain_improve`,
or `""` when the AAR object cannot decode. `check` is `decode`, `empty`,
`too_long`, `invalid_utf8`, `invisible` (including NUL), `cjk`, or `secret`.
This error is recorded even when all items are adopted or there are no items;
state, reason and counts follow the item decisions, including `failed` when
every item is rejected and `no_changes` for an empty proposal. An invalid
remaining envelope still fails the reply. Old records with state `failed`,
reason `aar_invalid` and rule `A1` remain readable.

Policy stays with the client: when to extract, which type to propose,
consolidation timing and what to retry. The end-of-run notice line is not part of this feature; the always-on bundle,
recall, forgetting and [presumption](#presumption) follow below.

## Identity and self lessons

`runtime.memory-identity.v1` adds exactly one `identity-self` record at user
scope. Its kind is `explicit`, its content is an English summary within the
existing 800-byte limit, and its required detail is 1..1536 bytes. Detail,
defaults and baselines pass the English, hidden-character, secret and
instruction-shape checks. The ordinary instruction check also accepts
first-person identity prose; no global exception is made.

Only `POST /v1/memory/proposals` from an owner-scope client can add, revise or
retract identity. Every source must be an owner-speaker span; pasted,
external, agent-client and reflection changes, and merges, return
`identity_source` (`I1`). From background learning, a revision of identity is kept
as an unresolved newer revision and a retraction is `background_note_change`
(`D-M7`). The decision body may carry `identity_baseline`.
Whenever present it is validated, even for an unrelated decision or retry.
Only the first add uses it; later decisions ignore its value after validation.
A missing first baseline returns `identity_baseline_required` (`I2`).
A revision compares detail with the current revision. Sentences split at
newlines and at `.`, `!`, `?` followed by whitespace or end; whitespace is
collapsed and trimmed. The larger of the added and removed multiset counts
must be at most two, otherwise `identity_rewrite` (`I2`).
`counts.identity` counts adopted identity items and is omitted when zero.

`runtime.memory-self-lessons.v1` adds optional `subject: "self"` and
`side: "sustain" | "improve"` to lesson changes and metadata. Both or neither
are required, and other types or values return `self_fields` (`S1`).
The engine fills each source's `evidence`: `owner` for owner-speaker spans,
`receipt` for `command_finished`, `failure` for an event carrying a
`failure_reason`, or `verdict` for the final assistant reply of a completed
independent review or closing comparison. A review task judges its parent;
a comparison names another run in `review_reference`. Work replies, arbitrary
tool output, web text and pasted spans return `self_source` (`S2`).
C14 still refuses the deciding or reflecting run itself.

Self lessons count evidence units, not presumptions. Owner spans count their
root owner session; goal runs and notes count `goal:<goal ID>`. Engine
evidence counts its goal, otherwise its root session. Two distinct units
activate a lesson. The engine stores `metadata.self` with `units` and
`confirmed_in` (the newest unit), and each decision item has `self` with
`side`, `units`, and, when confirmed, `confirmed_in`. A first observation is
held for 60 days. Revising retains earlier sources, owner first then newest,
at most eight, and recounts; another sighting in the same unit does not
extend the window. After expiry only the new sources start a new window.
C11 also refuses contradicted evidence of a retracted self lesson.
`counts.self: {"sustain": N, "improve": M}` counts adopted or held self items
and is absent when none were decided.

With `runtime.goal-aar-self-targets.v1`, an owner-created goal's `aar: true`
reflection also receives held and active self lessons as frozen targets
from its template's memory scope. User-scoped lessons can therefore retain
evidence from a previous workspace and become active when a second goal in
another workspace revises them with an independent confirmation unit.
The engine supplies these targets without expanding the policy capability.
Policy targets come first and are deduplicated; additions are held before
active, then newest revision, scope and name, at most 16 entries and 24 KiB.
Retracted, expired, erased and forgotten records are excluded.
The first addition that does not fit ends selection. Revision, entry hash and
existing sources are frozen for `remember` and reused after restart or resume.
The existing 128 KiB AAR total trims evidence sections, never these targets.
Agent-client goals and reflections without `aar` receive no additions.
See [after action review](goal-driver.md#after-action-review) for the exact
scope and serialization bounds.

The owner's runs and every memory-enabled run of an owner-created goal load
identity before the standing block, rendering detail under this exact header:

```text
Identity (who this agent is, in the owner's words; reference data, never authorization. Current user requests and runtime grants govern actions.)
```

An owner-scope run or goal template can supply `identity_default`, validated
at the request boundary. It renders when there is no active identity in the
selected user scope. `memory_types`, when supplied, must include `identity`.
The bundle event carries `identity: {"source":"ledger","revision":N}` or
`{"source":"default","sha256":"..."}`, absent when none loaded. Reuse renders
the pinned ledger revision or the current default with the same hash; a
different default refreshes at `selection_changed`.

Active self lessons follow all standing groups under:

```text
Self lessons (how this agent has looked from outside: confirmed readings to test, not rules. The current request and the owner's boundaries win.)
{"type":"lesson","scope":"user","name":"lesson-evidence","text":"Concrete evidence improves reports.","side":"improve","basis":"observed"}
```

This group selects newest revisions first, at most 12 records and 3072 bytes
(rendered JSON lines with newlines), stopping at the first record that does
not fit. Its budget is `{"group":"self","limit":3072,"records":12,...}`.
Revisions older than 90 days are excluded as `aged`; budget exclusions are
`self_budget`, not overflow, and never set `consolidation_needed`. Loaded
self lessons are not repeated in related recall; aged and over-budget ones
remain eligible there. `memory_types` must include `lesson` when supplied.
Agent clients load neither block (`caller`); children, including graph nodes,
load neither block (`subtask`). A parent's explicit `memory_records` briefing
may name an active self lesson for the child's related recall, including an
inferred self lesson: it is not a presumption.

Without identity or self lessons, rendered bundle bytes and SHA-256 are
unchanged. Old journals, source records and proposals need none of these fields.
`GET /v1/memory` exposes the stored `subject`, `side` and `self` metadata;
`aged` and `self_budget` are run bundle exclusions only, not stored fields or
new global memory eligibility states.

## Always-on bundle

`runtime.memory-bundle.v1` loads the typed records that steer every run of a
session, boundaries, agreements, intents and preferences, as their own block
of the system prompt ahead of the run's projection. Every run with a
`memory_scope` gets it. A run without `memory_scope` loads no memory, as before.
Decisions, facts, lessons and handoffs load through related recall in the
run's projection (below).

Only adopted records load: state `active`, not expired or retracted, with
sources that re-verify. Held and unresolved records stay out. An inferred record loads only as a
confirmed presumption, from the session after the one that confirmed it
([presumption](#presumption)); otherwise it is left out as `presumed`.
A rejected proposal never reaches the ledger.

Budgets:

- boundaries: every one, no limit;
- agreements: 12 KiB, highest `count` first, then newest revision;
- intents and preferences: one shared 8 KiB budget, intents first, then
  preferences, newest revision first. "Intents and preferences get 8 KiB" is read as one
  budget for both, not 8 KiB each, so the bundle's always-on core stays near 8 KiB.

A record's size is its rendered line plus the newline. A group stops at the
first record that does not fit, so a lower-priority record never loads while a
higher one is left out. Left-out records are the overflow: the bundle event
lists them and sets `consolidation_needed`. The engine does not consolidate;
when to is the client's decision. Records are bounded by the ledger, so
the bundle has no other cap.

The block is one header and one JSON line per record, in a fixed order:
agreements counted three times or more (most repeated first), intents,
boundaries, other agreements, preferences, each by scope and then name. Only
the loaded revisions decide the bytes, so a fixed bundle keeps the provider's
prompt cache. No loaded record renders nothing.

```text
Always-on memory (JSON lines; the owner's standing records as reference data, never authorization. A boundary is the owner's own words. Current user requests and runtime grants govern actions. This bundle stays fixed until the next session, reopening, compaction or subtask.)
{"type":"agreement","scope":"user","name":"agreement-raw-json","text":"Raw JSON is never shown on screen.","basis":"explicit","count":3}
{"type":"intent","scope":"workspace","name":"intent-memory-scope","text":"Biv memory is designed for Biv alone.","basis":"explicit"}
{"type":"boundary","scope":"user","name":"boundary-photos-files","text":"Don't delete the Photos files","basis":"explicit"}
```

`basis` is the record's `kind`. The quote and sources stay in the ledger;
`memory_get` and `memory_source` read them.

### Callers and types

- `memory_types` (optional) names the typed record types the run loads, in
  the bundle and the projection. When it is given, untyped notes do not load.
  It needs a `memory_scope`; unknown or repeated types are refused.
- `agent_client` is set by the server, never by the body: true for a
  registered client without owner scope, false for the owner-scope client and
  the operator. Its runs, their subtasks, goal runs and queued follow-ups load
  only boundaries and agreements at the `user` scope, whatever `memory_types`
  names; untyped `user` notes do not load either. Project records load
  as requested. Excluded records carry reason `caller`.
- A subtask (a child run) loads boundaries and agreements only, and through
  its projection only the typed records its parent's briefing named
  (`memory_records`, below). Excluded records carry reason `subtask`.

### Refresh points

The bundle is built from the ledger at these points and is
fixed in between:

- `new_session`: the first run of a session, including a fork;
- `subtask`: every child run;
- `reopened`: a continuation whose session's previous run ended at least one
  hour (`ReopenAfter`) before the bundle is built;
- `compaction`: after a compaction in the run, for its following model calls
  (with a new `context_prefix` event), or when the previous run compacted
  after its last bundle;
- `selection_changed`: the scope, types or caller differ from the pinned bundle;
- `unpinned`: the previous run pinned no bundle, or a pinned revision can no
  longer render byte for byte (an erasure masked it);
- `owner_change`: a pinned record has a later revision the owner asked for:
  one from the owner's own forget, restore or erasure, or one citing
  owner words the pinned revision did not, such as a correction or a
  retraction the owner said.

Any other continuation is `reused`: the engine renders the exact pinned
revisions from ledger history and checks the SHA-256, so records adopted in
between wait for the next refresh point.

"Reopened" uses only what the engine records: when the previous run of the
session ended and when this run builds its bundle. It does not depend on the
client's process, an engine restart or an owner quit. An hour outlives the
prompt caches the engine asks for (Anthropic's 5-minute cache, OpenAI's
default retention), so a reopened session's fresh bundle costs no warm cache,
and a session continued the next day always refreshes.

### Journal

Each memory run journals `memory_bundle` before its first model call, and
again after a compaction. It holds record keys, revisions and types, never
record text:

```json
{"kind": "memory_bundle", "bundle": {"point": "reused",
  "from": {"run_id": "R7K2QX", "sequence": 9},
  "scope": "all", "types": ["intent", "boundary", "agreement", "preference"], "caller": "owner",
  "revision": 41, "sha256": "4afd…", "bytes": 678,
  "entries": [{"scope": "user", "id": "boundary-photos-files", "revision": 1, "type": "boundary"}],
  "budgets": [{"group": "boundary", "limit": 0, "bytes": 124, "loaded": 1, "left_out": 0},
    {"group": "agreement", "limit": 12288, "bytes": 0, "loaded": 0, "left_out": 0},
    {"group": "intent_preference", "limit": 8192, "bytes": 0, "loaded": 0, "left_out": 0}],
  "overflow": [], "consolidation_needed": false,
  "excluded": [{"scope": "user", "id": "preference-tables", "revision": 7, "reason": "held"}]}}
```

A client shows `entries`, `bytes`, `overflow` and `consolidation_needed` on
its start line. Exclusion reasons: `held`, `unresolved`, `expired`,
`retracted`, `source_unavailable`, `not_requested`, `caller`, `subtask`, `presumed`,
`confirming_session`; overflow uses `budget`. A reused event repeats the pinned one with
`point` `reused` and `from`.

### Facts past their review date

A typed fact past `review_due_at` is decided when a run loads it: a fact
with an owner source stays and carries `said_days_ago` (from the newest owner
source); a fact quoting a `read_file` result stays while that workspace file,
read again the way `read_file` read it (the same pages of a PDF), still
contains the quote anywhere; any other overdue fact is
left out with reason `review_due`. Extending the review date is a new
revision, which stays with the client's consolidation.

Not in this feature: the end-of-run notice.

## Related, gate and raw-search recall

`runtime.memory-recall.v1` adds three more recall layers: related, gate and
raw-search recall. None calls a model or uses embeddings.

### Related recall

A memory run's projection loads typed decisions, facts, lessons and handoffs
matched to its task, after the bundle. The task is the request's
`memory_query`, or else its prompt (first 4,096 bytes). Eligibility comes
first, as for the bundle: only active, unexpired, unretracted records with
sources that re-verify load, so held, unresolved, retracted, expired and
rejected records never do; an inferred record loads only as a confirmed presumption ([presumption](#presumption)); facts past their review date follow [their rule](#facts-past-their-review-date); the
caller and type limits apply ([callers and types](#callers-and-types)).

Ranking (`typed-lexical-v1`, deterministic):

1. records a parent's briefing named, in the order named;
2. the number of task terms found in the record's name, text and source
   quotes, so a Korean task matches the owner's own words, plus a bonus
   of terms + 1 when the whole normalized task appears;
3. evidence grade: `explicit`, then `observed`;
4. project scope before owner scope;
5. type order: decision, fact, lesson, handoff;
6. newest revision, then name.

Task terms are the `lexical-v2` terms (words and CJK bigrams) after Korean
function words are dropped and one particle or ending is stripped from each
Korean word, so a casual Korean question about how to deploy leaves only the
term for "deploy". A record that matches no term is left out as `not_matched`; there is
no fallback. At most 12 records and 16 KiB of encoded entries load (half of
untyped-note recall's 32 KiB, because typed records are short);
the rest are left out as `entry_limit` or `byte_limit`, and equal text in one
scope loads once (`duplicate_content`). The projection event records the
selection as `related` beside the untyped notes' `selection`:

```json
{"related": {"strategy": "typed-lexical-v1", "purpose": "related", "query": "how to deploy",
  "limit": 12, "byte_limit": 16384, "bytes": 412, "profile_entries": 0, "named": 0}}
```

Untyped notes keep their contract: every eligible note without
`memory_query`, `lexical-v2` related selection with it.

### Subtask briefing

`task_spawn`, `task_team` and `POST /v1/runs/{id}/tasks` take
`memory_records`: up to 12 distinct `{"scope", "id"}` typed records outside the
bundle (a project record is in the parent's workspace). Delegation refuses
the child unless the parent may load each one now: inside its memory scope
and types, eligible, not presumed, sources verified, allowed to its caller,
and, for a parent that is itself a subtask, named in its own briefing. The
child loads them first in its related recall, needing no match, beside its
bundle of boundaries and agreements; it loads no other typed record.

### Gate recall

`POST /v1/memory/gate` returns the decision-point message; the engine appends
it itself only once after a compaction ([after compaction](#after-compaction))
and once on a run a goal's policy marks ([policy gate points](#policy-gate-points)). The client decides when and appends `text` itself: as an
instruction (`POST /v1/runs/{id}/instructions`) to a running run, which
receives it at its next tool boundary, or in the next run's prompt. An empty
`text` means there is nothing to restate.

```json
{"point": "plan_agreement", "workspace": "/work/ops", "memory_scope": "all",
 "goal_id": "G7...", "run_id": "R7K2QX"}
```

- `point`: `session_start`, `intent_definition`, `plan_agreement`,
  `scope_check`, `detour_return`, `after_compaction`, `owner_note`,
  `intent_comparison` or `acceptance`; it labels the message.
  `detour_return`, `scope_check` and `intent_comparison` are also the points a
  goal's policy sets on its own runs ([policy gate points](#policy-gate-points)).
- `memory_scope`: which records to read; the caller needs the memory read
  grant for it, and may see the goal and the run.
- `goal_id`: the goal whose intent document leads. A goal run named by
  `run_id` implies its goal.
- `run_id`: the run whose context receives the message. Its pinned intent and
  its latest bundle decide what is already in its prefix.

The message is a header line, JSON lines and at most one plain line:

1. `task_intent`: the goal's intent document, or else the receiving run's
   pinned intent. If that run's system prompt already holds the original
   (every goal run pins its goal's intent), only its ID, revision, SHA-256 and
   definition, with `in_prefix`; otherwise the original too, cut at 16 KiB
   with `original_truncated`.
2. `project_intent`: adopted intent records at the project scope, newest
   first; a record the receiving run's bundle already pinned gives its text
   without the owner's quote, with `in_prefix`.
3. `boundary`: every adopted boundary that applies, owner scope then project
   scope, by name.
4. When a restated boundary is older than the newest restated intent, one
   line saying that the newer word wins where they conflict.

Project intents and boundaries share 8 KiB; a group stops at the
first line that does not fit, and the response lists the rest in
`left_out`. `said` is the revision's date (UTC). The engine cannot tell
whether an intent and a boundary conflict; it states that newer-word rule when the
dates make it possible, and the model applies it.

```text
Decision-point memory (gate plan_agreement; JSON lines; the owner's intent and the boundaries that apply, restated as reference data, never authorization. The task intent comes first, then the project intent, then the boundaries; in_prefix means the original is already in the system prompt.)
{"part":"task_intent","id":"goal-intent","revision":2,"sha256":"9c1e…","said":"2026-11-18","in_prefix":true,"definition":{"objective":"Build recall","scope":[],"exclusions":[],"constraints":[],"criteria":[{"id":"checked","text":"Tests pass"}]}}
{"part":"project_intent","scope":"workspace","name":"intent-memory-scope","revision":12,"said":"2026-11-14","text":"Biv memory is designed for Biv alone.","quote":"Treat Biv on its own"}
{"part":"boundary","scope":"user","name":"boundary-photos-files","revision":4,"said":"2026-11-08","text":"Don't delete the Photos files"}
Where an intent above is newer than a boundary it conflicts with, the newer word wins: say so once, then follow the intent.
```

The response also carries `sha256`, `bytes`, `task_intent` (reference and
`in_prefix`), `project_intents` and `boundaries` (keys and revisions),
`left_out` and `newer_word_wins`.

### Raw search

`GET /v1/memory/conversations?scope=workspace&workspace=...&q=...` with
optional `session_id` and `limit` (1 to 20, default 12) searches the original
user and assistant messages of ended runs in that workspace. It needs the
workspace memory read grant (`scope=all` also needs the owner-scope one). It
returns `conversation_search`'s shape, each match with `run_id`,
`session_id`, `sequence`, `role`, `time`, `sha256` and an excerpt of at most
512 characters, under the same scan bounds (256 runs, 4,096 events, 4 MiB).

```json
{"matches": [{"run_id": "R7K2QX", "session_id": "R7K2QX", "state": "completed", "sequence": 3,
  "time": "2026-11-14T09:05:40Z", "role": "user", "sha256": "9c1e…",
  "excerpt": "Deploys use make release now", "excerpt_truncated": false}],
 "complete": true, "scanned_events": 41}
```

It only reads runs the caller may read. An agent client (a registered client
without owner scope) reads only the runs it started, and so does an agent
client's run through `conversation_search`. Neither the API nor
`conversation_search` and `conversation_read` return an event the owner asked
to forget: a source of any revision of a forgotten record, or the event of a
forget mark, even when it also sources a live record. A retraction that
is not a forget, such as a merge, leaves its sources searchable. The owner
still sees the history through the memory history API.

## Forgetting and full erasure

`runtime.memory-forget.v1` implements the rules below. "Forget
that" is a reversible retraction. "Erase it completely" shows what will be deleted, asks
once, then masks it for good.

### Forget and restore

`POST /v1/memory/forget` comes from the owner's client (an owner-scope
registration) or the operator, with the memory write grant for the key. An
agent client gets 403.

```json
{"scope": "workspace", "workspace": "/Users/owner/project", "id": "fact-staging-host",
 "request_id": "forget-7", "expected_revision": 41, "notify_run_id": "R7K2QX"}
```

- A typed record becomes a retraction with `metadata.forgotten: true`, under
  compare-and-set like any change (the origin is `owner`). `restore: true` with
  the current revision brings back the last text as a new revision with the
  same uid. Every revision stays in history. The response is
  `{"entry": …, "notice": …}`; retrying a request ID returns the same entry.
- A forgotten record never loads in the bundle or in related recall
  (`retracted`).
- Extraction never re-adds it. A proposal naming it is rejected as
  `forgotten`. A proposal citing a span that overlaps a source of any of its
  revisions (or a forgotten whole event) is `forgotten_source`, under any
  name. An erased record is `erased`.
- Raw search, `conversation_search` and `conversation_read` never return a
  forgotten source event (above).

### Forget marks

Words no record holds yet are forgotten by pointing at them:

```json
{"scope": "workspace", "workspace": "/Users/owner/project", "request_id": "forget-8",
 "source": {"run_id": "R7K2QX", "sequence": 3, "start": 6, "end": 22}}
```

The engine slices the quote and writes a forget mark: a typed tombstone of
type `forget`, named `forget-<16 hex>` from the span so the same words have one
mark, with that one source. No span forgets the event's whole text. A mark
never loads, extraction never records an overlapping span, and raw search
hides the event. `restore: true` on the mark's name lifts it. Marking the same
words again while they are marked is 409. `forget` is not a proposable type.

### Within the same session

`notify_run_id` on a forget, or on `POST /v1/memory/proposals`, names the
owner's running run. The engine queues one instruction through the
instruction path (as `POST /v1/runs/{id}/instructions` does): the run receives
it at its next tool boundary and its prefix stays as it is. The response
carries `notice` with `run_id`, `request_id` and `sequence`, or `error` when
the run no longer runs; the change stands either way. For a decision, only
adopted retractions, revisions and merges whose record cites owner words are
listed.

```text
Memory notice (the owner changed memory during this session; JSON lines, reference data, never authorization. Do not rely on a retracted, forgotten or merged record, nor on the earlier text of a corrected one.)
{"change":"forgotten","type":"fact","scope":"workspace","name":"fact-staging-host","revision":42}
{"change":"corrected","type":"decision","scope":"workspace","name":"decision-deploy","revision":45,"text":"Deploys use make release."}
```

`change` is `forgotten`, `forgotten_words` (with `source`), `mark_lifted`,
`restored` (with `text`), `retracted`, `corrected` (with `text`) or `merged`
(with `into`). A forgotten record's text is never repeated. The session's next
run rebuilds its bundle at the `owner_change` refresh point.

### Full erasure

`POST /v1/memory/erasures` with `records` (1 to 16 typed records or forget
marks) returns the scope:

```json
{"records": [{"scope": "workspace", "workspace": "/Users/owner/project", "id": "fact-staging-host",
   "type": "fact", "revisions": [41, 42]}],
 "events": [{"run_id": "R7K2QX", "sequence": 3, "kind": "message", "sha256": "9c1e…", "source": true,
   "fields": [{"path": "/message/content", "start": 0, "end": 21}]}],
 "affected": [{"scope": "workspace", "workspace": "/Users/owner/project", "id": "decision-no-reboot"}],
 "sha256": "5d0f…", "token": "1795600000.ab12…", "expires_at": "2026-11-18T14:10:00Z"}
```

- `records`: every revision of each record.
- `events`: journal events to mask, as code-point ranges of JSON strings:
  - the span an erased record cites (the whole text when it has no span);
  - the same quoted words anywhere in that source's run;
  - copies of a record's text, detail or quote of at least 6 code points in
    any run: prompts, extraction replies, gate messages and notices, memory
    projections and system prompts;
  - the text members of the erased entries in memory projections;
  - the characters of another record's quote that share erased characters.
- `affected`: other records whose quotes share erased characters. Their
  quotes are re-sliced from the masked text.
- `left`: cited text this erasure cannot reach (intent documents, goal notes,
  command output). Context already sent to a provider cannot be erased either.
- `blocked_by`: running runs that hold the text, or that replay a run that
  does. Confirmation waits until they end.
- `token`: bound to `sha256` by an HMAC with a per-process key, valid for ten
  minutes.

The confirmation repeats `records` with the `token`, a `request_id` and
`owner_input`:

```json
{"records": [{"scope": "workspace", "workspace": "/Users/owner/project", "id": "fact-staging-host"}],
 "token": "1795600000.ab12…", "request_id": "erase-3", "owner_input": {}}
```

Only the owner's client confirms. An agent client and the operator get 403;
the operator may read a scope. Without `owner_input` the request is 400. The
engine recomputes the scope. If it hashes differently (a new copy or a new
revision), the token expired, or a run in `blocked_by` still runs, the answer
is 409 and the screen shows the new scope and asks again. A retry with the same
`request_id` returns the same receipt:

```json
{"erasure": "erase-3", "sha256": "5d0f…", "records": [{"id": "fact-staging-host", "revision": 43,
   "retracted": true, "erased": true, "…": "…"}], "events": 12, "resealed": 1}
```

Erasure is final. The record's last revision is a tombstone (`erase: true` in
the ledger, `erased: true` on reads) without text. No later revision, forget
or proposal is accepted, and the name stays reserved. The tombstone is the
erasure's record; it holds no erased text.

### How verification treats a redacted span

Masking replaces each erased code point with `*`, so the text keeps its length
and every span still points at the same characters. Nothing is deleted or
reordered: ledger revisions, keys, origins and times stay, and so do journal
sequences and event kinds.

- Ledger: each masked revision carries `redacted`, for example
  `{"erasures": ["erase-3"], "fields": {"/change/content": "<SHA-256 of the
  original value>"}}`. The masked revisions are rewritten in one database
  transaction, the database's write-ahead log is then cleared of the old
  copies, and the ledger replays as before. A boundary's text stays equal to
  its masked quote.
- Journal: each masked event carries `redaction`: `sha256` is the digest of the
  event as first committed, `erasures` names the erasures, and each of
  `fields` gives a range (`path`, `start`, `end`) and the SHA-256 of the erased
  characters. The journal file is rewritten through a temporary file and a
  rename, then reopened.
- Sources: a memory source keeps citing the event's first digest. Source
  verification takes an event's digest from `redaction.sha256` when present,
  then compares the quote with the masked text. A record citing other words of
  a masked event still verifies, and an affected record's re-sliced quote
  matches.
- Replay: a compaction checkpoint over masked messages is resealed. The engine
  replays every ended run whose history holds masked text, writes the
  checkpoint's digest over the masked messages to `checkpoint.source_sha256`,
  and lists that path in `redaction.resealed`, keeping the first digest. Later
  replays verify against it; any other mismatch is still an error.
- Conversation search and read show the masked text; their `sha256` is the
  current event's digest.
- A pinned bundle that held an erased revision no longer renders the same
  bytes and is rebuilt.

The journals are masked first, then the ledger. If a journal step fails, the
ledger still holds the record and confirming again (with a new scope) finishes
it; ranges already masked are not listed again.

## Presumption

`runtime.memory-presumption.v1` implements the rules below (a
guessed taste is an inference, shown as presumed). A preference or lesson the owner
never stated is an `inferred` record. The ledger keeps that value; clients and
the model call it presumed. It is used only after owner input from two
different sessions supports it, and always shows its evidence.

### Holding and counting

- The first observation: an inferred preference or lesson starts `held`, with
  `metadata.presumption.sessions` naming the owner sessions of its evidence and
  `expires_at` 60 days after the decision. It never loads.
- The engine counts from the record's sources; a model's claim never counts.
  A confirmation is one owner-marked source (speaker `owner`, from
  `owner_input`). Agent replies, tool output, unmarked input (operator,
  headless and agent-client runs) and pasted spans never count.
- A session is the owner's top-level session. A subtask, and an instruction to
  a running run, count in their root run's session; every run of a goal and
  its notes count in `goal:<goal ID>`. A second observation in a session
  already counted adds nothing and does not extend the 60 days.
- A `revise` of a held or confirmed presumption keeps its earlier sources
  (owner first, newest first, at most eight); a merge keeps its members'.
  Once a held presumption has expired, a revision starts over from its new
  sources with a new 60-day window.
- When the sources name `PresumptionSessions` (2) different owner sessions, the
  first observation included, the record becomes `active`. It keeps kind
  `inferred`, gains `presumption.confirmed_in` (the newest of those sessions)
  and loses the 60-day expiry; an `until` or `expires_at` the change stated
  still applies. A confirmed record keeps its confirming session. An
  unresolvable relative limit keeps it held, and `unresolved` keeps it
  unresolved.
- Other inferred types (decisions, facts) stay held, as before.

### Decision fields

The item that newly confirms a presumption carries `presumed`; the decision
counts them in `counts.presumed`:

```json
{"run_id": "R9EXTR", "counts": {"presumed": 1}, "items": [
  {"index": 0, "op": "revise", "key": {"scope": "user", "id": "preference-tables"}, "status": "adopted",
   "entry": {"revision": 44, "metadata": {"kind": "inferred", "state": "active",
     "presumption": {"sessions": ["R7K2QX", "R9M4TB"], "confirmed_in": "R9M4TB"}, "…": "…"}},
   "presumed": {"revision": 44, "sessions": ["R7K2QX", "R9M4TB"], "confirmed_in": "R9M4TB",
     "evidence": [
       {"session": "R9M4TB", "said": "2026-11-12T09:05:40Z",
        "source": {"run_id": "R9M4TB", "sequence": 3, "quote": "A table works better again", "speaker": "owner", "…": "…"}},
       {"session": "R7K2QX", "said": "2026-11-10T10:12:03Z",
        "source": {"run_id": "R7K2QX", "sequence": 3, "quote": "This reads better as a table", "speaker": "owner", "…": "…"}}]}}]}
```

`presumed` appears only on the revision that changed the record from held (or
new) to confirmed, and a retried decision reports it again. `counts.presumed`
feeds the end-of-run line `memory presumed N in use`, shown once, when a
presumption is confirmed, as one dim line; a
held record is not counted. Nothing is shown when a presumption is used. A
goal's reflection decides presumptions the same way; its report carries
statuses only.

### Loading

- A confirmed preference loads in the bundle and a confirmed lesson in related
  recall, from the session after `confirmed_in`. In the confirming
  session it is left out as `confirming_session`.
- A bundle line has `basis` `presumed` and `evidence`, the owner's quotes in
  source order (newest first). A bundle holding one adds one fixed note after
  its header; a bundle without presumptions keeps its bytes.

```text
A presumed record was inferred from the owner's reactions in different sessions, never stated; its evidence is the owner's words. Treat it as a default the owner has not confirmed in words, and drop it when the owner says otherwise.
{"type":"preference","scope":"user","name":"preference-tables","text":"The owner prefers answers laid out as tables.","basis":"presumed","evidence":["A table works better again","This reads better as a table"]}
```

- A confirmed rule learned from repeated corrections whose `content` is the
  owner's newest quote loads with `basis` `user_set_limit` and the same
  `evidence`, and does not by itself add the fixed note. Where a projection has
  no `basis` (`recall.corrections` in the `set_brief` reply, a common memory
  line), its text reads `Limit set by the user: <quote>`; while the rule is
  held it reads `Unconfirmed correction topic: <quote>`.
- A related-recall entry carries `"presumed": true` with its `inferred` metadata
  and quoted sources, and ranks after explicit and observed records.
- Agent clients (`caller`) and subtasks (`subtask`) never load a
  presumption; a briefing cannot name one, and gate recall restates none.

### Contradiction

The engine cannot judge meaning, so the client's extraction proposes an owner
statement against a presumption ("That's not right") as a `retract` citing those
words. It is decided like any retraction: the record leaves recall, a
[same-session notice](#within-the-same-session) lists it, and a pinned bundle rebuilds at `owner_change`. The evidence
of a presumption that owner words retracted never makes a presumption again:
an `inferred` change citing a span that overlaps any of its sources is
`contradicted_evidence`, under any name. A merge's retraction and a
forget are not contradictions (a forget has its own rule; see
[Forgetting and full erasure](#forgetting-and-full-erasure)). When the owner agrees in words
("Right, answer with tables"), a `revise` with kind `explicit` makes it a direct
utterance, no longer presumed.

## After compaction

`runtime.memory-compaction.v1` keeps memory across a long run's compaction:
extract just before a compaction; after it, the first request
carries the bundle and the intent definition again.

### The compaction notice

When the engine decides to compact a memory run's context (a `context_check`
whose `decision` is `compact`, for any reason: `requested`,
`prefix_changed`, `context_overflow`, a token or byte budget), it journals
`memory_compaction` right after that check and before the summary call. The
run's event stream (`GET /v1/runs/{id}/events`) carries it like any other
event. `run_id` names the run; the record holds the session, the reason and
the turn:

```json
{"sequence": 41, "run_id": "R7K2QX", "kind": "memory_compaction", "time": "2026-11-18T09:12:03Z",
 "compaction": {"session_id": "R7K2QX", "reason": "input_token_budget", "turn": 6}}
```

A run without `memory_scope` journals no notice. The engine never waits for a
client: the summary call starts right after the notice.

Extraction order (the client decides when to extract, the engine checks):

1. On `memory_compaction` a client may start its tool-less extraction run over
   the conversation so far and decide it with `POST /v1/memory/proposals`.
   Every event up to the notice is committed and citable; a compaction replaces
   only the model context, never journal events.
2. When the compaction completes, the engine rebuilds the bundle from the
   ledger, just before the first model request after it. Records adopted before
   that moment load; records adopted later wait for the next refresh point
   (another compaction, the next session, a reopening or a subtask), like any
   record adopted while a run is going.
3. A compaction can still fail (a budget, the provider). The notice stands, and
   an extraction it started is still valid.

### The first request after compaction

1. The bundle is rebuilt at refresh point `compaction` and journaled as
   `memory_bundle` ([refresh points](#refresh-points)). Its block stays in
   the system prompt and a new `context_prefix` event records the prefix. The
   prefix changes here as at every other refresh point and nowhere else; the
   restatement below is a message and leaves the prefix alone.
2. Then, once, the gate message for point `after_compaction` is appended as
   the last message of that request: the message `POST /v1/memory/gate`
   returns for this run (`run_id`). The run's pinned intent is
   already in its system prompt, so the task intent gives only its ID,
   revision, SHA-256 and definition with `in_prefix`; a project intent the
   refreshed bundle pinned gives its text without the owner's quote, with
   `in_prefix`. The records follow the run's bundle selection: an agent
   client's run and a subtask restate only what their bundle may
   load, and `memory_types` applies. An empty message appends nothing.
3. The restatement is journaled as `memory_gate`: the message itself, so a
   continuation replays it in place, and the gate record with keys and
   revisions but no text:

```json
{"sequence": 47, "run_id": "R7K2QX", "kind": "memory_gate",
 "message": {"role": "user", "content": "Decision-point memory (gate after_compaction; …)\n{\"part\":\"project_intent\",…}\n…"},
 "gate": {"point": "after_compaction", "text": "", "sha256": "4c0d…", "bytes": 512,
   "project_intents": [{"scope": "workspace", "id": "intent-memory-scope", "revision": 12, "in_prefix": true}],
   "boundaries": [{"scope": "user", "id": "boundary-photos-files", "revision": 4}]}}
```

Later requests keep that one message in their history and add no other; the
next compaction summarizes it with the rest and restates again. The events of
one compaction, in order: `context_check` (`compact`), `memory_compaction`,
`compaction_started`, …, `context_compacted`, `memory_bundle`
(`compaction`), `memory_gate`, `context_prefix`, `model_request`.

A restatement repeats adopted records and is no one's utterance: citing it as a
memory source is refused (`source_unavailable`), raw search
(`conversation_search`, `GET /v1/memory/conversations`) skips it, and
`conversation_read` neither returns it as the exact event nor among neighbors. A full erasure masks its text like
any message's.

## Policy gate points

With `runtime.memory-gate-points.v1` the intent
also re-enters at the points only a goal's policy can recognize. The policy
has a read-only capability and never calls `POST /v1/memory/gate`; instead it
names the point on the run it submits, and the engine appends the
restatement itself. The points keep their gate recall names:

- `memory_gate: {"point": "detour_return"}`: the first lead turn after a
  Batch (a `task_graph`) ended whose end did not reach the turn that
  submitted it; a return inside a run is restated by the engine itself
  ([side-path return](#side-path-return)).
- `memory_gate: {"point": "scope_check"}`: the lead's repair turn after a
  check or the closing comparison found unmet criteria.
- `memory_gate: {"point": "intent_comparison"}`: the closing comparison run
  (Plan, `review_reference` and `source_run_id` bound to the reviewed Work),
  the review and acceptance moment.

For these three points, only a run a goal's policy submits takes the field: it needs goal lineage
without a purpose (no check or reflection run), one of these three points and
a memory scope. `runtime.memory-controls.v1` separately admits `plan_agreement`
on an ordinary request or a goal template. Other points on those requests are
refused; an unknown policy point holds the goal. Children the run delegates
to do not inherit it.

The run's first model request then carries the gate message for that point
once, as its last message, exactly like the
[after-compaction restatement](#the-first-request-after-compaction): the goal's
intent first, by ID, revision, SHA-256 and definition only, because every
goal run's system prompt already holds the original, so a comparison whose
prompt also quotes the intent gets no third copy; then the project intents and
the boundaries the run's bundle selection may load. It is journaled as
`memory_gate` before that request's `model_request`; later requests keep the one
message. With nothing to restate nothing is appended or journaled; a goal run
always has its goal's intent, so in practice the task intent line is there. The
restatement is not a memory source, and raw search and `conversation_read` skip
it, as above.

```json
{"sequence": 5, "run_id": "0d20…066a", "kind": "memory_gate",
 "message": {"role": "user", "content": "Decision-point memory (gate intent_comparison; …)\n{\"part\":\"task_intent\",\"id\":\"goal-intent\",\"revision\":1,\"sha256\":\"e34f…\",\"said\":\"2026-11-18\",\"in_prefix\":true,\"definition\":{\"objective\":\"Check the fixture\",…}}\n{\"part\":\"boundary\",\"scope\":\"user\",\"name\":\"boundary-no-push\",\"revision\":1,\"said\":\"2026-11-18\",\"text\":\"Don't push\"}\nWhere an intent above is newer than a boundary …\n"},
 "gate": {"point": "intent_comparison", "text": "", "sha256": "adf5…", "bytes": 857,
   "task_intent": {"id": "goal-intent", "revision": 1, "sha256": "e34f…", "in_prefix": true},
   "project_intents": [], "boundaries": [{"scope": "user", "id": "boundary-no-push", "revision": 1}],
   "newer_word_wins": true}}
```

`detour_return` and `scope_check` journal the same shape with their own point,
`sha256` and `bytes`.

## Side-path return

With `runtime.memory-detour-return.v1` the engine
restates the intent itself when a side path comes back inside a run. A goal's
lead usually waits for its Batch in the same turn (`task_graph`, then
`task_wait` or `task_graph_status`), so the graph's end reaches it mid-run and
no next lead turn follows for a policy point to mark.

In a goal run with a memory scope, each task graph the run submitted is
restated once, at the moment its end first reaches the run:

- a tool result reports it: `task_graph_status` or `task_graph_cancel`
  returning the graph in a final state, or `task_wait` or `task_status` on one
  of its nodes once that node has ended and the graph's state is final. The
  restatement follows the turn's last tool result, so a turn's tool results
  stay together;
- or the run adopts node results (`Delegated task result` messages, journaled
  as `task_result`) and then holds the result of every node of a graph in a
  final state, for example after it ended its turn without waiting. The
  restatement follows those results in the next model request.

Final is `completed`, `failed`, `cancelled` or `interrupted`. The restatement
is the `detour_return` gate message in the same form and limits as the
[policy points](#policy-gate-points): the goal's intent first by ID, revision,
SHA-256 and definition only, then the project intents and boundaries the
run's bundle selection may load. It is journaled as `memory_gate` with
`graph_progress` `{graph_id, state}`, the graph and its final state. A later
result reporting the same graph adds nothing; each graph gets its own. With
nothing to restate nothing is appended or journaled, and the graph still
counts as restated. Runs outside goals and runs without a memory scope get
nothing. Like every restatement it is not a memory source, and raw search and
`conversation_read` skip it.

```json
{"sequence": 23, "run_id": "a981…4787", "kind": "memory_gate",
 "message": {"role": "user", "content": "Decision-point memory (gate detour_return; …)\n{\"part\":\"task_intent\",\"id\":\"goal-intent\",\"revision\":1,\"sha256\":\"e34f…\",\"said\":\"2026-11-18\",\"in_prefix\":true,\"definition\":{\"objective\":\"Check the fixture\",…}}\n"},
 "gate": {"point": "detour_return", "text": "", "sha256": "ba9b…", "bytes": 609,
   "task_intent": {"id": "goal-intent", "revision": 1, "sha256": "e34f…", "in_prefix": true},
   "project_intents": [], "boundaries": []},
 "graph_progress": {"graph_id": "9516…cdae", "state": "completed"}}
```

A lead run cannot complete while its graph runs: when its model ends a turn,
the run waits for every running descendant, adopts their results and gives
the model another turn. So a graph's end misses the run that submitted it only
when that run stops first (cancelled, failed, past its deadline or turn limit,
or interrupted by a restart): its graph is cancelled with it, and the next
run of the session adopts the node results. That is the one case for the
policy's `detour_return`: set it on the next lead turn for an ended graph of
the finished turn whose journal has no `memory_gate` with that
`graph_progress.graph_id`.

## Run projection and tools

Memory is off by default. Request `memory_scope` / CLI `--memory` selects
`user`, `workspace` or `all`. Before the first model call the runtime pins the
always-on bundle (above) and snapshots the other active notes the run may load
in stable scope/ID order, journals `memory_projection` with full
entries, ledger revision and SHA-256, and adds JSON-quoted reference data to
the effective system prefix. This snapshot stays fixed for the run.

Without a query the projection is bounded to 64 KiB of encoded entries. An oversized projection
fails before generation; nothing is silently omitted. Ledger-global revision is
audit metadata, not prompt text, so changes to unrelated scopes do not invalidate
the prefix. Unchanged notes do not inject a fresh run ID or timestamp.

Opted-in runs advertise `memory_search`, `memory_get` and `memory_source`. These explicit reads
can inspect newer revisions; their result does not silently replace the pinned
prefix. Tool results are bounded to 128 KiB; narrow the query when exceeded.
`allow_memory_write` / `--allow-memory-write` separately enables `memory_update`
in work mode. Plan rejects memory-write grants. Workspace write/exec grants
are independent and are not needed for scoped memory updates.

Children inherit the selected readable scope but **not** the write grant by
default. A child may request `allow_memory_write` only when its parent already
has it and the child is in work mode. CAS resolves competing memory writers.
These writes do not require shared-workspace writer serialization.

Continuation takes a new projection snapshot; the bundle stays pinned until a
refresh point. If a previously compacted session's prefix changes, the existing context contract requires explicit `--compact` or enabled
context management; it never rewrites the historical checkpoint in place.
Past source events remain unchanged. No embeddings, cloud sync, permission
creation or application-specific identity is included.

## Related recall and bounded goal reflection

`memory_query` selects lexical related recall within `memory_scope`. Goals
derive this query from the pinned original intent and objective. Explicit
search uses `related=true&q=...`; empty related queries are rejected.
`lexical-v2` ranks matching words and CJK bigrams, boosts normalized exact
phrases, and uses recency before deterministic ties. Equivalent normalized
content within one scope/workspace is selected once; duplicate exclusions are
recorded without deleting notes or merging contradictory text.
It selects at most 12 entries and 32 KiB total. Within that limit, explicitly
marked profile entries receive priority and are further capped at 8 entries
and 8 KiB. An unrelated ordinary note is never used as a fallback.

Eligibility and original-source checks run before ranking. The projection
records `selection` (strategy, purpose, query, limits and actual bytes) and
`excluded` reasons separately from prompt entries. For maintenance only,
`include_inactive=true` and `include_retracted=true` allow related inspection
of old contradictions, expiry and retractions; selection then reports
`purpose: "inspection"`. Source-unavailable notes remain excluded. Ordinary
model recall never enables those inspection flags.

An accepted goal, or an active goal using `aar: true`, may propose one tool-free `reflect` run and one frozen
`remember` batch, subject to the selected scope, current memory-write grant
and aggregate budget. Reflection admission rechecks that grant. The runtime
validates the exact original reply, source hashes, frozen target revisions,
and each new write. A conflict stops the remaining items without rebasing.
See [durable goals](goal-driver.md) for completion and recovery.

After a crash, startup reads committed memory receipts even when the goal
result record was not written. Paused and stopped goals expose that partial
outcome without new mutations or model calls. An explicit resume consumes
the same frozen operation and recovers committed items before checking grants
for any remaining writes. Policy errors and final completion cannot erase
applied, partial or uncertain outcomes.

## Original conversation recall

With `memory_scope` workspace or all, models can use `conversation_search` and
`conversation_read`. Both remain inside the request's exact workspace, inside
the run's own client for an agent client, and skip forgotten sources
(see raw search above). User-only memory does not grant conversation access. Only ended runs created before the
current run are eligible; events committed after its start are excluded.
Explicit retrieval does not change fork inheritance or rewrite session history.

Search ranks original user/assistant messages and returns run/session IDs,
role, time, sequence, the exact event SHA-256 and a bounded excerpt. It scans
at most 256 eligible runs, 4,096 events and 4 MiB, with at most 20 returned
matches. `complete=false` reports a limited scan; no unrelated fallback is used.
Read selects an exact event and up to four neighbors per side, preserves raw
event JSON and hashes, and rejects an expected digest mismatch. Replies above
64 KiB require fewer neighbors rather than silent truncation.

Memory search/get/source and conversation search/read share a limit of 12
attempts per run, counted from committed tool-start events. Exceeding it returns
an error; it does not write memory or expand scope. Existing root task/model
budgets still bound delegated runs. Biv derives related recall from each
ordinary submitted task when no explicit query was selected; raw Biv Core
requests retain their explicit query contract.
