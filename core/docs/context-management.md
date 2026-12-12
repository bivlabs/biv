# Context budgets, native compaction and restart

Biv Core keeps the durable transcript separate from the active model context.
Compaction appends a checkpoint; it never deletes or rewrites source messages.
The runtime uses the selected provider's native compactor, not an unsigned text
summary or a fallback model/account. The one exception is a session moved to
another route whose window cannot hold the history it inherits: the receiving
model itself writes a text [handoff summary](#handoff-summary).

## Controls

The diagnostic CLI and version-1 run request expose the same optional controls:

| CLI | JSON | Meaning |
| --- | --- | --- |
| `--context-bytes` | `context_bytes` | Core-input byte ceiling, 1,024..4,194,304; omitted/0 means 4 MiB |
| `--context-window-tokens` | `context_window_tokens` | Explicit effective window for the selected model; positive values enable provider preflight counting, at most 1,073,741,824 |
| `--context-margin-tokens` | `context_margin_tokens` | Additional nonnegative safety reserve; requires a window, default 0 |
| `--compact-at-tokens` | `compact_at_tokens` | Soft trigger using fresh input count with preflight enabled, otherwise last reported normalized input + output; 0 sets no explicit trigger (see automatic compaction) |
| `--compact` | `compact` | Compact existing session history before this task; requires a session |
| `--compaction-max-tokens` | `compaction_max_tokens` | Anthropic summary output allowance, 1..65,536; omitted/0 means 4,096 |
| `--compaction` | `compaction` | `auto` (default) or `off`; see automatic compaction below |
| none | `compaction_reserve_tokens` | Automatic trigger reserve below the model window, 0..1,073,741,824; omitted/0 means 16,384 |
| none | `compaction_keep_tokens` | Recent tokens an automatic compaction keeps verbatim, 0..1,073,741,824; omitted/0 means 20,000 |

OpenAI's standalone compact endpoint accepts no output-token limit; Biv Core
does not send or promise one there. The run deadline bounds all counting, model,
compaction and tool calls together. Compaction does not consume an ordinary model/tool turn.
Request defaults are resolved at execution, not rewritten into old requests,
preserving idempotency for omitted v1 fields.

The byte ceiling includes system text, serialized tools and serialized active
messages, including opaque native blocks. It is not a provider token window.
With the window omitted/0, the token trigger remains an observation of the
previous response, not a hard bound on the next request: newly appended prompts
and tool results are not in that count. Missing normalized input/output leaves
the observation unknown. This preserves old requests and journals.

Without enabled compaction, exceeding the byte ceiling fails before
generation. With compaction enabled, the runtime attempts one native compaction
at a safe boundary, then checks the byte ceiling again. No compactable prefix or
a still-oversized result fails explicitly; automatic compaction first retries
once keeping only the latest turn. There is no silent text truncation, model
switch or automatic API-key fallback.

## Automatic compaction

`runtime.compaction-defaults.v1` turns compaction on by default when a request
sets none of `compact`, `compact_at_tokens` or `context_window_tokens`, the
route's backend compacts natively (OpenAI API key and subscription, Anthropic
API key) and `compaction` is not `off`. The Claude Code route keeps Claude
Code's own compaction, and its byte ceiling counts only the messages that
Claude Code session has not seen yet.

- Trigger: [the model's window](#the-models-window) minus `compaction_reserve_tokens`
  (default 16,384), against the last reported input + output plus about one
  token per three bytes appended since (tool results, instructions). Without a
  known window, only the byte ceiling and a refusal trigger it. Every estimate
  of whether input fits a window counts one token per three bytes, Korean
  text's rate; English takes about four, so the estimate errs toward more
  tokens.
- Tail: about `compaction_keep_tokens` (default 20,000) of the most recent
  messages stay verbatim, cut where no tool round is split. Manual and
  prefix-change compactions keep the version-1 tail, the latest turn.
- Time: the summary call gets max(120 s, 2 ms per source token), at most 30 minutes.
- Refusal: when the provider refuses a request as longer than the model window
  before any output, the run compacts once and resends; a second refusal fails
  with `context_limit`.
- A prefix change compacts only a context that was already compacted.

## The model's window

A run folds tool results and estimates fit by its model's window, and applies
no `model_limits` rule to do so. The window comes from `context_window_tokens`,
from the run's own model lookup (`max_tokens: 0` or `model_limits`), from a
backend that describes its models by name at no cost, or from the window the
engine keeps. The engine looks each route and model up at most once per process,
on the first run that needs it, through the same describe path, keeps the window
in memory and looks it up again after 24 hours. A describe made anyway (`GET
/v1/models`, `GET /v1/models/catalog`, a run with `max_tokens: 0` or
`model_limits`) refreshes it. A run waits at most 5 seconds for a lookup. A
failed or slow lookup never fails the run, which uses a window kept earlier or
else the byte rule, and the next lookup waits 5 minutes. Nothing is persisted.

Each run journals its window once, as `model_window` with `tokens` and `source`
(`request`, `model_info`, `name`, `lookup` or `kept`); a run without one folds
by the byte rule. The OpenAI subscription catalog reports a window, and the
Anthropic API does when its model record has `max_input_tokens`; the OpenAI API
reports none, so its runs fold by the byte rule. On the Claude Code route the
backend keeps the window Claude Code reports for each model in its own result
line (`modelUsage`) and describes the model by name with it, at no call. The
first run on a Claude Code model in an engine process has no window yet, so its
turn total is bounded by the byte rule only; Biv Core accepts this.

## Tool results

A turn's tool results never stop the next turn for their size. When they do
not fit, the model receives them folded; the journal keeps every result whole.
With a known window ([the model's window](#the-models-window)), the input budget
T is the window minus the output reserve (`max_tokens`) and
`context_margin_tokens`: each result is folded to at most the smaller of 25,000
tokens and T/8, and the turn's results together to at most T/2, at one token
per three bytes. Without a known window the byte rule applies: each result at
most an eighth of the byte ceiling (`context_bytes`, default 4 MiB), all of them
at most half, and a folded result keeps at most 16 KiB. The byte ceiling bounds
a known window's shares too. On the Claude Code route a result's share is never
above the 500,000 bytes its tools declare to Claude Code, which would move a
larger result to a file those tools cannot read. A result over its share keeps its start; when the
turn's results still exceed the turn's share together, the largest are folded
to one common size, the largest that fits and never below 2 KiB, so the smaller
ones stay byte for byte.

A folded result keeps its start, cut at a line boundary in valid UTF-8, and ends
with one notice: the tool, its size, the bytes shown and not shown, and to read
the rest by calling the tool again narrowed (`read_file` with `offset_bytes` and
`limit_bytes`, a narrower search, or a command that prints less) instead of
repeating the call. A `tool_results_folded` event records the decision once
(`tool_result_fold.results`: `tool_call_id`, `tool`, `original_bytes`,
`kept_bytes`). Every conversation rebuilt from the journal, after a restart, in
a continuation or without provider state, applies the same decision, so the
model-facing history and its prefix stay stable. The byte and token checks count
the folded input. Results journaled before this event existed are not folded
later. History before the current turn stays compaction's job.

## Handoff summary

With `runtime.handoff-summary.v1`, a run that moves a session to another route
(`allow_route_change`, a model slot's fallback) checks the history it inherits
against the new model's window before the first model call. Native state of
other routes is left out as before. When the inherited history reaches the
automatic threshold (window minus `compaction_reserve_tokens`), estimated from
its bytes at one token per three bytes, the context check decides `compact`
with reason `route_window`.

If the part to summarize fits one native compaction call it is compacted
natively. Otherwise the receiving model, with no tools, summarizes it in parts
that fit its window at the same rate: each message becomes one JSON line
without provider state or image bytes (a very long line keeps its start and
end), and each call gets the summary of the parts before it. The final summary
replaces the summarized messages as one user message opening with
`HandoffSummaryHeader`, the
most recent tail stays verbatim, and `context_compacted` records reason
`handoff_summary`. Each call records `compaction_started`, `model_metrics` and
`usage` with `purpose: "handoff_summary"`, counts against a goal's model calls
and gets the compaction time limit. No other model or account is used; an empty
answer or a failed call fails the run with `context_limit`. A summary can leave
out detail; the original transcript stays in the journal.

The same summary is the one stronger pass when native compaction still exceeds
the byte or token budget (a native summary can keep messages verbatim): the
messages before the latest turn are summarized, the summary opens with
`OverflowSummaryHeader`, `context_compacted` records reason `overflow_summary`,
and with a context window the result is counted again. A `model_recovery`
records the pass ([recovery](recovery.md)); if it does not fit, the run fails
with `context_limit` and no further pass is made.

## Preflight token budget

Set `--context-window-tokens` to an effective limit supported by the explicitly
selected model/account. Biv Core does not discover capacities, infer them from
model names or silently apply a default window. The caller must choose the limit.

```text
input budget = context window - max_tokens - context_margin_tokens
```

The result must be positive. `max_tokens` reserves output space; the margin is
additional headroom, not another name for the output limit. `max_tokens: 0` is
resolved to the model's reported output maximum first; a GPT route without a
reported maximum keeps 0 and therefore reserves no output space. Before generation,
the provider counts the current system instructions, tool definitions and full
active input, including the new user prompt, native state and all completed tool
results. Measured zero is valid; missing, malformed or failed counts are not zero.

| Authentication route | Counting contract | Recorded kind |
| --- | --- | --- |
| OpenAI API key | `POST /v1/responses/input_tokens`, truncation disabled | `provider_count` |
| Anthropic API key | `POST /v1/messages/count_tokens`, same API key and native-state beta | `provider_estimate` |
| Claude subscription (Claude Code route) | None; Claude Code manages its own context | Unavailable |
| OpenAI OAuth | No verified subscription counting contract; explicit preflight requests fail before inference | Unavailable |

Anthropic documents this count as an estimate that can differ from generation
usage. An explicit margin can provide headroom, but does not prove that every
provider request fits. Counting also adds an HTTP request and latency before
each generation. Unsupported models/accounts or endpoint failures fail the run;
there is no alternate account, API-key route or byte-to-token fallback.

A count above the input budget triggers one native compaction if a completed
prefix exists. `compact_at_tokens`, when positive, is an earlier soft trigger
against this fresh count, not the old usage observation. A new task with no
compactable history may proceed below the hard budget even if the soft trigger
is already reached; an over-budget first task is rejected before generation.
Manual, changed-prefix and byte-triggered compaction need not count the old
input first, but require a counting capability before the summary starts.

After compaction, the replacement **and the entire retained tail** are counted
under the next generation's system/tools/output limit. Only a result within
both byte and input-token budgets can be committed as a checkpoint. A failed
recount or still-oversized result fails without installing it or generating.
The original transcript and tool outcomes remain available; tools are not
repeated. The compactor itself may reject input outside its provider limits.

For GPT OAuth, keep the window at 0 to use the existing byte/observed-usage
controls. This limitation does not disable its existing native compaction.

## Boundaries and native state

At the start of a continued run, compaction covers prior history and leaves the
new user task verbatim after it. Within a tool loop, it covers exactly the input
of the preceding model request. That model's assistant response and **all** its
tool results remain together, verbatim, after the checkpoint. All tool calls
finish before compaction begins. A recovered tool call with an unknown outcome
still receives an explicit unknown-result message rather than re-execution.

OpenAI API keys use `/responses/compact`. Every returned output item is retained,
not just the encrypted `compaction` item. GPT OAuth uses the current subscription
client's streaming `/responses` compaction request kind, carried in
`client_metadata["x-codex-turn-metadata"]` and its compatibility header, plus a
final `compaction_trigger` input control. That trigger is not saved in history. It
requires exactly one encrypted checkpoint and retains original user messages
verbatim in front of it; old assistant/tool turns are represented by the encrypted
state. Long user-only histories therefore may not shrink enough to meet a byte
ceiling. The subscription `/responses/compact` path is not used.
Anthropic uses a non-streaming Messages request with
`compaction: {"type":"summarize"}` and `compact-2026-09-04`. The signed block is
kept unchanged and the beta accompanies subsequent requests carrying it.
Unsupported accounts/models fail rather than switching compaction strategies.

Thinking blocks retain the required `thinking` string even when it is empty.
Older Biv Core records that omitted this empty field are repaired only in the
outbound JSON: the signature and unknown fields stay intact and the source
journal is not rewritten. Provider errors expose only fixed diagnostic categories,
not echoed prompts, native signatures or credentials.

System instructions and tool definitions used for generation are saved as a
private `context_prefix` event without credentials. When a continued run changes
that prefix and compaction is enabled, the old history is summarized under the
recorded old prefix before generation uses the new instructions/grants.
A prefix change on an already-compacted context with compaction disabled is
rejected: explicitly use `--compact` or a new session. This avoids silently
invalidating the thinking retained after a checkpoint.

Old journals without a prefix event remain readable. A requested compaction of
such history uses the current prefix; historical prefix equality cannot be
established. Provider rejection is preserved, not hidden by dropping signatures.

## Durable events and accounting

- `context_check` / `context`: turn, actual core bytes, byte ceiling, nullable
  `last_reported_tokens`, trigger, decision and reason. Preflight adds `stage`
  (`before` or `after_compaction`), `window_tokens`, `output_reserve_tokens`,
  `margin_tokens` when nonzero, and `input_budget_tokens`. Successful counts add
  `token_count` (`input_tokens`, `kind`, `source`); `count_duration_ms` measures
  the counter call, excluding credential resolution. A failed call can have a
  duration without a count. A measured zero remains present.
- `context_prefix` / `prefix`: actual system and tool definitions, once per run.
- `compaction_started`: a native summary call was about to start.
- `model_metrics` and `usage` with `purpose: "compaction"`: separate compaction
  duration/usage, including reported usage on a failed summary. First text is
  null because these calls return an opaque/signed result, not streamed prose.
- `context_compacted` / `checkpoint`: source message count and SHA-256,
  canonical replacement messages, before/after byte counts and trigger reason.

The checkpoint is synchronized to disk before it becomes the next model input.
Replay verifies its source prefix hash and preserves the unsummarized tail.
The same projection is reconstructed after restart. A partial last journal line
is uncommitted; it cannot replace history. A crash after the committed checkpoint
can resume from it without running the compactor again. A failed/cancelled
compaction never installs a checkpoint. The run remains failed/cancelled and a
new explicit continuation can use the original context.

Anthropic on-demand compaction bills `usage.iterations`, while ordinary top-level
reply counters are zero. Biv Core sums iteration counts without double-counting
those reply fields. Unreported counters remain unknown. Compaction usage is not
treated as the active context's token size. Neither reduced byte size nor one
successful native summary guarantees summary quality or lower total cost.
Preflight counts are decision evidence, never additional billed `usage` events.

## Example

Continue an existing session with the same provider/auth/model/workspace and
force one compaction before the new task:

```sh
./bin/biv-core run --provider anthropic --auth api-key --model "$BIV_CORE_MODEL" \
  --workspace "$PWD" --session "$SESSION_ID" --compact \
  --prompt 'Continue the agreed task from its recorded state.'
```

For automatic triggering, set `--compact-at-tokens` to an explicit threshold
appropriate to the model and workload. Keep permission flags intentional on
every new run; prior grants are not inherited.

For fresh counting on a supported route, supply the caller's verified effective
window and chosen safety margin:

```sh
./bin/biv-core run --provider anthropic --auth api-key --model "$BIV_CORE_MODEL" \
  --workspace "$PWD" --max-tokens 4096 \
  --context-window-tokens "$BIV_CORE_CONTEXT_WINDOW" \
  --context-margin-tokens "$BIV_CORE_CONTEXT_MARGIN" \
  --prompt 'Read go.mod and report its module name.'
```

## Primary contracts

- OpenAI standalone compaction and canonical output:
  https://developers.openai.com/api/docs/guides/compaction
  https://developers.openai.com/api/reference/resources/responses/methods/compact
- Anthropic on-demand compaction and iteration usage:
  https://platform.claude.com/docs/en/build-with-claude/compaction-on-demand
- Preserved thinking and stable prefix conditions:
  https://platform.claude.com/docs/en/build-with-claude/compaction-thinking-blocks
- Provider token counting and estimation limits:
  https://developers.openai.com/api/docs/guides/token-counting
  https://developers.openai.com/api/reference/resources/responses/subresources/input_tokens/methods/count
  https://platform.claude.com/docs/en/build-with-claude/token-counting
  https://platform.claude.com/docs/en/api/messages/count_tokens
