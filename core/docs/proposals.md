# Separate proposal reports

A proposal records possible later work. Recording one does not change intent,
completion criteria, grants, execution state or the follow-up queue.

The client selects an actual assistant text event from an ended run and binds
the report to that event's sequence and SHA-256, plus the run's exact admitted
intent reference when the run has one. The source hash is SHA-256 of `json.Marshal(source_event)`;
the original event and all native fields remain in the run journal.

## API

- GET `/v1/runs/{id}/proposals`: original `proposal_recorded` events.
- POST `/v1/runs/{id}/proposals`: `request_id`, `intent {id, revision, sha256}`,
  `source_sequence`, `source_sha256`, and `items`. For a run admitted without
  an intent, such as a planning run, omit `intent`; the stored `proposal` then
  has no `intent` and says `"no_intent": true`.

Each item has an ID, a single-line title, a detail and an out-of-scope rationale.
There are 1..16 items, unique IDs, titles at most 256 bytes, and detail/rationale
at most 4,096 UTF-8 bytes each. The HTTP body limit is 192 KiB. Each run can have
at most 32 reports, under its existing 32 MiB evidence budget.

The run must be terminal. A source must be an actual assistant text event from
that run without tool calls. Another or omitted intent for a run that has one,
any intent for a run that has none, a missing/different source or a changed
request retry is rejected. The same ID/body returns the original event,
including after restart. A different request ID cannot record the same source
again. Reports from failed/cancelled/interrupted runs do not relabel those runs.

The stored `proposal` contains the complete request. This proves which source
was cited and what the client recorded; it does not authenticate an author,
prove the proposed feature is worthwhile, or authorize implementation.

## Project inbox

Feature `runtime.proposal-inbox.v1` gathers one workspace's recorded
proposals, groups repeats and keeps what the owner did with each group.
Recorded `proposal_recorded` events never change.

- GET `/v1/proposals?workspace=ABS`: `{workspace, entries}`. Each entry has
  `key`, `title`, `content` (the item's detail) and `rationale` from its newest
  record, `count`, `first_seen` and `last_seen` (event times), `sources`
  `[{run_id, sequence, sha256, item_id}]` in recording order and `state`.
  `sequence` and `sha256` name the `proposal_recorded` event; the hash is
  SHA-256 of `json.Marshal(event)`. Entries are newest `last_seen` first.
- POST `/v1/proposals/state`: `{workspace, key, from, to, request_id}`;
  HTTP 201 receipt `{workspace, key, from, to, request_id, revision, changed_at}`.

Grouping is deterministic. Items are taken in recording order (event time,
then run ID, event sequence and item position). Two items match when their
normalized titles are equal (lowercase letters and digits only, so case,
whitespace and punctuation are ignored), when the Jaccard similarity of
their word sets is at least 0.7, or when one title paraphrases the other. A
word set holds the lowercase words of three or more letters or digits in the
title and detail. A title's significant words are the same kind of words from
the title alone, minus the filler words `add`, `create`, `make`, `build`,
`write`, `use`, `new`, `the`, `and`, `for`, `with`, `that`, `this`, `from`,
`into` and `a`. Two titles paraphrase each other when the smaller
significant-word set has at least two words and all of them are in the other
title's set: "Add a folder README" and "Folder README" match, while "Add
tests" and "Add tests for the parser" do not, because `tests` is one word.
Each item joins the
oldest group with any matching item, otherwise it starts a group; under one
matching rule groups never merge. The key is `p` plus 24 hex digits of SHA-256 of the group's first item
(`run_id`, sequence, item ID), so it never changes as the group grows.

Every entry starts `recorded`. Allowed changes are recorded to `in_report`,
`chosen` or `left`, and `in_report` to `chosen` or `left`; `chosen` and `left`
are final. Any other pair is invalid (HTTP 400). `from` is compare-and-set:
an entry no longer in `from` is a conflict (HTTP 409). An unknown key is HTTP
404. An identical `request_id` and body returns the original receipt, also
after restart; the same ID with another body is a conflict. Changes are
appended to one file per workspace under the engine data directory
(`proposal-inbox/`), and `revision` is the change's position in that file.

A changed matching rule can move an item that headed its own entry into
another group. The state stored under its former key then applies to the
entry that now holds it: an entry takes the strongest state among its items'
keys (`chosen` or `left` over `in_report` over `recorded`), and between two
final decisions the most recent change wins. POST with a former key is a
conflict (HTTP 409) that names the current key and writes nothing; re-read the
inbox and use that key. The file is never rewritten. Reading refuses only
broken lines, including a key whose own state would move back or leave a
final state.

Reading needs the read grant on the workspace. Changing a state needs what
recording a proposal needs: the control grant and execution authority over
every run the entry's sources came from (the `run-execution` check of POST
`/v1/runs/{id}/proposals`). Goal-scoped clients cannot change states.

Grouping is per workspace for now. When the memory ledger gives projects an
ID, the inbox can group by that project ID instead. Biv announces the inbox
when its work ends; Biv Core only keeps and serves it.

## Biv-owned interpretation

Biv asks for an optional `biv-proposals` fenced block, kept separate from
the `biv-plan` block:

````text
```biv-proposals
{"version":1,"items":[{"id":"later","title":"Optional interface","detail":"Consider it in another task.","rationale":"The current task only asks for a parser."}]}
```
````

Absence means no proposal block. A duplicate, incomplete, oversized or invalid
block is an error; it is not converted into empty success or executable steps.
Unknown authority-claiming fields such as `approved` are rejected.

`biv proposals collect RUN` reads the latest assistant from a pinned terminal
prefix and records only that explicit block. It never falls back to an older
valid block. The mutation ID is derived from the source run and event, so an
uncertain collection can be repeated unchanged. `biv proposals list RUN`
reads the original reports. A run without an admitted intent is collected
without `intent`.

Biv's later goal workflow calls this collection at its reporting boundary.
Biv Core does not parse Biv fences, interpret the proposed work, or start it.
