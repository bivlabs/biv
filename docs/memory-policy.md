# Automatic memory policy

Biv adds memory automatically; it does not ask for confirmation of every
inference. It never rewrites a note on the memory list in the background: a
change it notices is kept beside the note as a newer note for the person to
settle, and only a habit Biv worked out is confirmed or removed on the person's
own words. A memory is reference data, never execution
permission or authenticated-human approval.

Biv owns extraction, classification and bounded reflection policy.
Biv Core owns the ledger, source resolution, scope/grant enforcement and
model execution. Memory access remains within the explicitly selected
user/workspace scope and write grant.

## Adoption and corrections

- Preserve direct statements, observations and inferences as different kinds.
  An `explicit` entry needs an exact quotation from a retained original intent
  whose caller is declared human. This is source attribution, not identity
  authentication or proof that the extracted statement is true.
- Store original source references and mutation reasons. Corrections use the
  existing note's exact revision and append history; they never overwrite an
  old record. A conflict is not permission to rebase silently.
- Resolve contradictions when the evidence supports a correction. Otherwise
  keep the note `unresolved` and exclude it from ordinary recall. Do not ask
  merely because a memory is being organized. Ask only when unresolved
  ambiguity prevents an actual task decision.
- Retraction is reversible exclusion from future recall. It does not delete
  source events, earlier notes, historical prompts or provider-side context.
  Permanent removal happens only through the user's full erasure (below),
  which the user confirms once on the screen; expansion of shared access
  keeps the existing owner-approval boundary.

## Recall and time

Eligibility precedes relevance: scope, retraction, unresolved state, expiry
and source availability are checked before a note may enter model context.
An explicit read may show an excluded note and its reason for inspection.
An expired note remains in history and does not become current merely because
its text matches a query. An unanchored relative time is not a permanent fact.

The run's projection is fixed when admitted to model context. Newer memory
records do not silently rewrite an in-flight conversation. Related recall must
be bounded, retain exact source/revision identities and never fill an empty
match with unrelated memories.

## Extraction and its triggers

With `runtime.memory-controls.v1`, `on` permits learning within existing
grants, `recall-only` permits recall but not learning or model memory writes,
and `off` also suppresses recall. The selected scope remains a ceiling, not
a grant. Changing mode does not erase journal events, retract adopted
memories, or withdraw context already sent to a model. The change receipt is
bound to its request ID and expected revision; read current state separately.

Before reading typed records or composing an extraction prompt, Biv checks
the source session's control and asks for eligibility by original run ID and
sequence. Only eligible events enter the prompt and its admission manifest.
Batches of up to 2,048 references retain event order; the batch size is not
a history cutoff. Disabled learning or no eligible sources starts no
extraction run and advances no position. Preflight is not a reservation:
the engine can still refuse admission or reject a proposed change. A
capability or policy lookup failure does not fall back to unmarked extraction.
Without the feature, legacy extraction remains available; disabling legacy
recall is not a guarantee that automatic learning is off.

With `runtime.memory-records.v1` the engine owns the invariant checks and
Biv owns the policy: when to extract and how a change is classified.
`client.ExtractMemory(ctx, workspace, session)` gives one tool-less Plan run
(`max_turns` 1, on the engine's `light` slot, else its `plan` slot, otherwise
the session's own route) the session's conversation since the last extraction
and the existing
typed records, then asks the engine to decide its version-2 reply
(`POST /v1/memory/proposals`). Each event in the prompt is marked with its
`run_id`, `sequence` and length in code points, and each line starts with its
code-point offset, so a change points at an exact span; the engine slices the
quote. Tool output stays out; an interjection is taken from
`instruction_queued` only.

The extraction position is the last event an extraction covered. It is derived,
not stored: an extraction run's request ID starts with `memory-extract-` and the
first line of its prompt records the session and the span
(`Biv memory extraction v1 session=S from=R1:4 through=R3:17`). The newest
completed one counts once the engine decides it; deciding again is idempotent,
so a decision lost after the run completed is recovered, and a reply the engine
refuses leaves its span (`from`) for the next attempt. A failed run never moves
the position (r3 1.4).

`biv memory extract` calls `ExtractMemory` for one session
([CLI](cli.md#memory-extraction)) and prints
`protocol.MemoryChangeCounts.Line()`, the faint end-of-run notice, empty when
nothing changed.

The screen learns in the background through the same `ExtractMemory`, which the
command line hands it on the registered engine's headless socket
(`internal/cli/memory.go`, `internal/screen/memory_learn.go`). It extracts a
conversation the person left for another (the first one on screen counts too,
so one a closed terminal ended is caught up), or one that stayed quiet for
`client.MemoryExtractionIdle` with no turn running. Only conversations a paired
screen attended are extracted, one at a time, never while a turn runs, and only
while every signed-in plan was read in the last 15 minutes with at least 20%
left in every window; otherwise the waiting ones wait for their next trigger.
It shows nothing on the screen, and quitting cancels the one in flight.

Owner words are marked by `owner_input` on the prompt, an interjection or a goal
note of a request sent through `client`. The screen instead marks each message
it sends with `input_source`: `typed` when the person typed the whole text,
`pasted` otherwise. Extraction runs are top-level runs of their own: a session
list hides them with `protocol.MemoryExtractionRequestID`.

## Forgetting, restoring and full erasure

With `runtime.memory-forget.v1`, "forget that" is a reversible retraction and
"erase it completely" shows what will be erased and asks once. Results are
answered in conversation; what changed shows on the faint end line.

- Plan and Work carry `protocol.MemoryRequestInstructions`. Only when the
  owner asks in that turn, the final reply adds one `biv-memory` block:
  `{"version":1,"requests":[{"op":"forget|restore|erase","scope":"user|workspace","name":"…"}]}`,
  or `{"op":"forget","quote":"<the user's exact words>"}` for words no record
  holds yet. The model never adds it on its own initiative and never claims an
  erasure.
- `client.ApplyMemoryRequests(ctx, workspace, runID)` acts on that block. It
  acts only when that run's turn carried `owner_input`; headless and agent runs
  never act. Nothing in Biv calls it today.
  - A name resolves to the record's current revision. Forget and restore go
    to `POST /v1/memory/forget` with request IDs derived from the run and the
    request's index, so calling again changes nothing twice.
  - A quote resolves to one exact match, in code points, in the user-marked
    words of the session: first its earlier runs, so the request that repeats
    the words does not count, then the run itself. A missing or repeated quote
    is skipped with a reason; otherwise the engine writes a forget mark over
    the span.
  - `notify_run_id` names a run still in flight in the same session, if there
    is one; it hears of the change at its next tool boundary (B1).
  - An erase only asks `POST /v1/memory/erasures` for the scope and returns it
    pending in `Erasures`. An erase by quote is skipped with a reason, and the
    words are forgotten instead.
  - `Retracted` counts forgotten records and forget marks, `Restored` restored
    ones, and `Skipped` gives one reason per request not acted on. `Line()` is
    the end-line notice (`memory retracted 1 · restored 1`), empty when nothing
    changed.
- `client.ConfirmErase(ctx, workspace, scope, owner)` sends a pending scope's
  token, a request ID derived from the scope's hash and `owner_input`. A 409
  (the scope changed, its token expired or a run in `blocked_by` still runs)
  is `client.ErrErasureChanged`: show a fresh `client.EraseScope` and ask
  again. `biv memory erase` only shows the scope.
- The screen does not use these calls. Over the connection it lists what Biv
  remembers (`memory/listRemembered`), forgets, restores or keeps one note at
  the revision the person saw (`memory/forgetNote`, `memory/restoreNote`,
  `memory/keepNote`), and for a full erasure reads a preview
  (`memory/previewErase`), asks once, and confirms it on its decision
  connection (`memory/confirmErase`), only while the connection that read the
  preview is still current (`internal/screen/conn/memory.go`).

## Presumption

With `runtime.memory-presumption.v1` a preference or
lesson the user never stated is an `inferred` record, held until owner-marked
input from two different owner sessions supports it. The engine counts the
sessions; Biv only shows the outcome and feeds the extraction.

- The decision of `POST /v1/memory/proposals` adds `counts.presumed` and, on
  the item that newly confirmed a presumption, `presumed` (`revision`,
  `sessions`, `confirmed_in`, `evidence`). `protocol.MemoryDecision` reads
  both and keeps the original response. `protocol.CountMemoryDecision` copies
  `counts.presumed` into `MemoryChangeCounts.Presumed`, so the end line says
  `presumed N in use` once, from the extraction whose decision confirmed it
  (one faint line when confirmed, nothing when used). The
  position recovery that decides a run again discards that result, so a
  retried decision is not shown twice.
- The extraction prompt lists held presumptions among the existing typed
  records, within the same 32 KiB, marked `"presumption":"held"`; a
  confirmed one is marked `"presumption":"in use"`. The client reads the
  ledger with `include_inactive` for this and drops every other inactive
  record again. A held presumption past its 60 days is still listed, because
  the engine restarts it on a revise.
- The extraction instructions (shared with the goal's typed reflection) say:
  a second sighting of a held preference or lesson is a `revise` of that
  record citing the new owner words, not a new record; owner words that
  contradict a presumption are a `retract` citing them. The engine cannot
  judge meaning, so this proposal is the only way a contradiction is seen.
  A change to any other note on the memory list is a `revise`, which the
  engine keeps as an unresolved newer note for the person to settle; they ask
  for no other `retract` and no `merge`, and the engine refuses one
  (`background_note_change`, rule `D-M7`).
- A goal's reflection is decided the same way, but its report carries
  statuses only, so a goal adds nothing to the end line.
- An engine without the feature sends no counts: the line, the prompt and its
  ledger read are unchanged.

## Identity

With `runtime.memory-identity.v1` the engine keeps one identity record: who
Biv is, in the user's words. It is the user-scope record `identity-self`
of type `identity`; its `content` is one sentence and its `detail` the whole
identity, at most 1536 bytes. Only the user's own words change it, and only
through the decision of `POST /v1/memory/proposals`.

- Until the first identity record exists, Biv's identity is its built-in
  draft, `protocol.IdentityDraft`. A request through `client` may carry it as
  `identity_default`, and the engine loads it as the run's first block; once a
  record is active the engine loads the record instead. A relay's goal
  template keeps the field, so the lead's turns load it too; Work steps are
  child runs and load no identity. Nothing in Biv sets the field today, so
  runs the headless CLI starts carry none.
- The extraction prompt shows the current identity: the record's revision and
  detail, or the draft while there is none. Only then do the extraction
  instructions say how the user's words about who Biv is change it: copy
  the current identity and change at most two sentences, `add` while the
  prompt shows the draft, `revise` the record otherwise (kept as a newer note
  for the user to settle), never `retract`.
- Every decision request carries the draft as `identity_baseline`. The engine
  checks a first identity record against it (at most two sentences changed)
  and ignores it otherwise.
- The engine counts an adopted identity change in `counts.identity`;
  `protocol.CountMemoryDecision` copies it into `MemoryChangeCounts.Identity`,
  and the end line says `identity revised`.
- An engine without the feature is sent none of this: the prompt, the
  instructions and every request are unchanged.

## Self lessons

With `runtime.memory-self-lessons.v1` a lesson can be about Biv itself:
`subject` "self" and `side` "sustain" (a practice to keep) or "improve" (a
shortfall to fix), both or neither. The engine holds one until its sources
span two units, sessions or goals, then confirms it (`metadata.self`:
`units`, `confirmed_in`) and loads it in the self block of Biv's own runs:
at most 12 records and 3 KiB, newest first. A held one expires after 60 days,
and a confirmed one not confirmed again for 90 days leaves the block (`aged`).

- The extraction instructions say that the user's corrections, rejections and
  praise of how Biv worked, not of what the work was, are self lessons,
  each one general rule and why, never the story of the incident.
- The extraction reads the ledger with `include_inactive` and lists every
  self lesson, held or left out of the block, with its `subject` and `side`,
  so a second sighting revises it instead of adding another, and the user's
  words that it is wrong retract it. Other inactive records stay out as
  before. A self lesson is never marked a presumption: it does not use the
  presumption counter.
- The relay's after action review ([memory-reflection.md](memory-reflection.md))
  proposes them too (at user scope when the engine supplies its self lessons
  and the relay reads user memory, else at workspace scope), sourced from engine records (check receipts, run
  failures, review and comparison verdicts) or the user's words, and revises
  the self lessons it is given as targets.
- An engine without the feature is sent none of this.

## The memory end line

Every memory count of one run goes on one faint line.
`protocol.MemoryEndLine(parts ...protocol.MemoryEndCounts)` sums its parts
and writes them in a fixed order, leaving out zero counts:

```text
memory +1 · corrected 1 · retracted 1 · restored 1 · erased 1 · unresolved 1 · presumed 1 in use · identity revised
```

It is empty when nothing changed. `MemoryChangeCounts.End()` and
`MemoryRequestResult.End()` give their shares, and both `Line()` methods are
`MemoryEndLine` of their own share, so their wording is unchanged
(`memory +1 · corrected 1`, `memory retracted 1 · restored 1`).
`MemoryEndLine(extraction.End(), result.End(), protocol.MemoryEndCounts{Erased: n})`
joins the shares of one run, for example `memory retracted 1 · erased 1`.
