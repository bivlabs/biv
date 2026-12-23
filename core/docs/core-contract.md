# Biv Core core and client contract

## Ownership

The core owns runs, tool execution, provider calls, credential refresh and
durable event sequences. A client is only a submitter/observer. Disconnecting
or interrupting `attach` never cancels a run. Cancellation and core shutdown
are explicit commands.

HTTP/JSON over a user-private Unix socket is the first IPC transport. The
socket lives in Biv Core's private data directory, alongside a process lock.
There is no listener on a public TCP interface. Biv and other clients use
this API and event cursor without importing the runtime implementation.

Instance storage is private to the core. The
generation selected by `storage-format` holds memory, model roster and slots,
quota, drafts, skill configuration, route settings, access metadata and login
transactions in `storage/<generation>/state.sqlite`. A new profile initializes this generation on first use. A legacy
profile must be migrated offline before either transport becomes ready. The original private access envelope remains the
signing-key source, and credentials remain in the vault. Run history, goals,
queues and other journals keep their existing files and sequence numbers.

## Roles

The **owner** is the person who runs this instance: whoever started the core
under their OS account and uses it through their own interactive client. The
owner's client is the one registered with owner scope (`"workspaces": ["/"]`,
`runtime.clients.owner-scope.v1`); input it marks as typed on the owner's
screen is owner input. The **operator** capability is local administration of
the instance's private root, not the owner's client. Other registered clients,
including agents, are scoped to exact workspaces. These are protocol roles, not
authenticated human identity: any process of the same OS user that can read the
private root can act as operator.

A **management capability** is an owner-scope registration holding the
`manage` grant (`runtime.client-setup.v1`). It may use the instance's
management routes in the operator's place: authentication changes and logins,
the Claude Code switch, recovery, skill root reloads, pack roots, folder skill
decisions, the model roster and diagnostic bodies. Registering, revoking or
setting up clients and stopping the runtime stay operator-only, so a delegated
key can never mint another. Wherever this contract says a management route
needs operator authority, a management capability also qualifies.

## Execution

Each submission has a caller-generated request ID. Repeating an identical
submission returns its existing run; reusing the ID with different content
is a conflict. A session has at most one active run. A run pins provider,
authentication mode, model, workspace, permission grants and execution limits.
No failure silently selects another account, model or billing mode.
Continuing a session keeps its workspace, provider, authentication mode,
model and account. A different selection starts a new session.

`runtime.session-route-change.v1`: a continuation or a fork that sets
`allow_route_change` may name another provider, authentication mode or model,
or run under the account signed in now, inside the same conversation. The
workspace never changes, and the engine still selects no route or account by
itself. The run then starts with a `context_route_changed` event whose
`route_change` holds `from` and `to` (`provider`, `auth`, `model`),
`account_changed`, `dropped_provider_state` and `restored_provider_state`.
Text, tool calls, tool results and images carry over. Provider-owned state
(encrypted reasoning, signatures, native compaction) is readable only by the
route that produced it, so the context is rebuilt from the original messages
with the state of the run's own route only
(`runtime.session-route-restore.v1`): state other routes wrote is left out
(`dropped_provider_state` counts those messages), state this route wrote
earlier is back (`restored_provider_state`), and a natively compacted part is
replaced by its original messages; the event records that replacement as a
checkpoint. An engine without the restore feature removes all provider-owned
state at every change. If the restored context exceeds the new model's budget,
the usual compaction and context-limit rules apply. Queued work stays on the
route and account of the run it queues behind. An engine without the
route-change feature cannot continue a session that changed route. Only a run
that made a model request sets the session's route, so a model-free run such
as `goal_check` causes no route change. A tool result that no earlier call in
the context asks for, such as a `goal_check` result, reaches every route as
user text `[engine result <call id>]` followed by the result, never as an
unpaired `function_call_output` or `tool_result`.

`runtime.provider-state-retry.v1`: when a provider refuses provider-owned state
it was sent back (HTTP 400 with `invalid_encrypted_content`,
`thinking_signature_invalid` or a rejected thinking block, including a 400
that names a thinking block of the sent history by its `messages.N` path and
does not ask for a missing one), the core rebuilds
the context from the original messages without any provider-owned state and
resends that turn, once per run. The `model_recovery` event has action
`drop_provider_state`, and a `context_provider_state_dropped` event carries the
checkpoint and `provider_state_drop.dropped`, the number of messages that lost
state. State refused this way is never restored on a later return to the route.
A second refusal fails the run with the provider's code as `failure.reason`.
`invalid_prompt` and `unsupported_content_type` can mask the same refusal on a
subscription route but also mean a real block; they are reported as the reason
and not resent. A refusal that arrives inside the response stream, or from the
compaction call, is not recognised.

`runtime.claude-code-route.v1` (advertised only while the route is on): the
Claude subscription route (`anthropic`, `oauth`) runs only through the owner's
own, unmodified Claude Code executable; Biv Core has no other Claude
subscription route. Claude Code makes the model calls and keeps the login
in this instance's own folder (`<data-dir>/claude-code`); the core holds no
token for the route, never reads or stores a Claude token, and
still executes every tool call itself with the same grants, approvals and
journal. `GET /v1/auth` reports the route from Claude Code's login
(`configured`, a `binding_id` that is a digest of the account, `auth_state`
`unverified` or `reauth_required`, and `sign_in_command`, the shell command
that signs Claude Code in to that folder), and the plan windows Claude Code reports
are recorded as quota status. `GET /v1/quota/query?provider=anthropic&auth=oauth`
asks Claude Code's own `/usage` command, which answers without a model call,
and records `five_hour`, `seven_day` and `seven_day_<family>` windows (a family
window such as `seven_day_fable` counts only that model family); should `/usage`
ever take a model turn, the core stops asking until it restarts. A browser login (`POST /v1/auth/logins`)
for `anthropic`, and saving (`POST /v1/auth`), refreshing or deleting an
`anthropic`/`oauth` credential, are refused with 409 `own_login_route`, whether
the route is on or off. `max_tokens` 0 is passed
through and Claude Code applies its own output limit; `model_limits` is refused
because the route has no model limits. `GET /v1/models/catalog` lists the
roster's models for the provider (`source` `roster`) and `GET /v1/models`
describes any model by name (`source` `claude_code`); both carry only the
efforts Claude Code accepts (`low` to `max`) and no limits. One tool call is taken per model turn, so
parallel tool calls appear as consecutive turns. A later run of the session
resumes the same Claude Code session and is given only what that session has
not seen. Claude Code's input stays open for the run (`--input-format
stream-json` with `--replay-user-messages`). With `runtime.claude-code-steer.v1`,
user-role input that reaches the conversation while a tool runs (steers,
finished task results, process notices) is written there as the user's own
messages before the tool's result goes back; Claude Code puts them after that
result in the same turn (checked with Claude Code 2.1.308). A message it had
not taken in when a turn ended opens a turn of its own, and the run answers
after that one. Input that arrives while the model only writes becomes the
next turn, which resumes the session. Stopping a run ends that input and
interrupts Claude Code (SIGINT) so it closes its turn and saves its session; a
process still there 3 seconds later is killed. With
`runtime.claude-code-images.v1`, images reach Claude Code as well: a
request's images, then images of earlier turns the session has not seen, go
as image blocks of the first message, and images on input written during a
tool go as image blocks of that message. Past 8 images or 16 MiB in one
message, the rest are named as not shown. Not available on this route: native
compaction, preflight token counting, live model listing and model limits. The API-key
route (`anthropic`, `api-key`) is the direct Messages API and sends no Claude
Code identity, user agent, app header or beta.

While the route is off (the default for a new instance), a run, model
inspection, catalog or quota query on `anthropic`/`oauth` is refused with 409
`claude_code_route_off`, and `GET /v1/auth` reports that entry with
`configured: false`, `auth_state` `not_configured` and `code`
`claude_code_route_off`. A Claude login stored by a release before 2026-11-21
is never read again; it stays in the vault untouched (credentials are never
deleted implicitly), and the owner may remove the `anthropic`/`oauth` record by
hand.

`runtime.claude-code-switch.v1` (always advertised by a runtime that has the
route): a client turns the route on and off while the runtime serves. Both
endpoints need the operator authority that guards `POST /v1/auth/logins`.
`GET /v1/auth/claude-code` answers `installed` (the executable was found),
`executable`, `version`, `enabled`, `signed_in`, `directory`,
`sign_in_command` (a shell line), `sign_in` (`argv` and `env` to start without
a shell), `terms_notice`, `terms_url` and, while Claude Code is not found,
`install_url`. `POST /v1/auth/claude-code` takes `{"enabled": true,
"accept_terms": true, "executable": "/path"}` or `{"enabled": false}` and
answers the same status. `executable` is optional. Without it the runtime uses
the one it kept; when it kept none, or that one is gone, it looks for `claude`
on its PATH, then under the home folder where Claude Code's installers and the
Node version managers put it (`~/.local/bin`, `~/.claude/local`, nvm, fnm,
Volta, asdf, mise, npm's `~/.npm-global`, pnpm, Bun). Where each Node version
has its own copy, the one installed last is used. The answers, the sign-in and
the next runs all use the executable found this way, so a removed Node version
does not turn the route off. Turning it on without `accept_terms` is refused with
400 `claude_code_terms_required` carrying `terms_notice` and `terms_url`; with
no executable found, 409 `claude_code_not_installed` carrying `install_url`;
a run admitted on the route while none is found gets the same 409.
A change is kept in the active generation's database, or in
`<data-dir>/claude-code/biv-core-route.json` on a file-backed instance. It applies
from the next admission: runs already admitted keep the backend they started
with, and the route's features appear or disappear in `/v1/capabilities` at
once. `biv-core claude-code status|enable --accept-terms [EXECUTABLE]|disable`
prints the terms notice on enable and refuses without `--accept-terms`; with a
runtime serving it goes through these endpoints, and when that runtime finds
none and no `EXECUTABLE` is given, it names the `claude` on this terminal's
PATH. An offline change is allowed
only on a file-backed instance, under the instance lock.

States: `running`, `completed`, `failed`, `cancelled`, `interrupted`.
`completed` means the model/tool loop ended successfully, not that the user
accepted the work or that every project check passed.

Events have a monotonically increasing per-run sequence. Attach replays all
events after its cursor before following new events. Slow/disconnected
observers cannot stall execution. Disk write failures fail the run rather than
advertise durable output. After core restart, unfinished runs are marked
`interrupted`; unknown tool side effects are never replayed automatically.
Continuing a session is an explicit new run with its own permission grants.

`runtime.session-import.v1`: POST `/v1/sessions/import` turns a session's
exported jsonl back into a new session in an exact workspace
([session export](session-export.md#import)). The new session's first run is
an import root that has already ended (`request.mode` `import`), with no
route, account or grants. It records only the portable conversation the way a
route change carries it, and `request.import` notes the source file. Nothing in
the file runs. The session's next run is an ordinary continuation
(`session_id`): like any new session's first run, it selects its own route and
account and has its own grants.

An optional `intent` reference pins an existing task-intent ID, revision and
document SHA-256. Admission validates its exact workspace and records the
complete intent receipt in the same first state event as the run. Later intent
updates do not alter admitted model context, grant permissions or imply
acceptance. The independent intake/revision API and its limits are specified in
[durable task intent](intents.md).

`observe_workspace: true` records a bounded direct-entry inspection in
`workspace_entry` on that same admission event. Model context receives that
original observation, session index and whether the run is delegated.
Identical retries and restart replay retain the original observation even if
the workspace later changes. Biv Core supplies the data; the client's
instructions decide whether and what to ask at project entry.

Every run's model context names its workspace and the git work tree that
contains it (root and branch, or that none was found), and says that tool
paths are relative to that workspace. A model harness may report a working
directory of its own: Claude Code runs in Biv Core's private
`claude-code/work` directory and reports it as not a git repository.

Separate [proposal reports](proposals.md) bind possible later work to an
immutable assistant event and, when the run has one, its admitted intent. They never modify the task,
grants, completion state or execution queue.

Optional [shared research tools](research.md) provide public source text,
fresh-profile Chromium search and rendered reads, and explicitly configured
profile reads. The core owns their processes, per-run budgets and original
`source_read` / `browser_read` events. Clients select modes and show receipts.
`read_source` returns text decoded to UTF-8 from its declared charset and an
HTML page as Markdown with absolute links, or its markup with `raw: true`.
`read_source` and `read_page` read a PDF or other document response the way
`read_file` reads a file; `read_page` turns to a public source read only when
Chromium cannot show the address (see research.md).

With `runtime.hosted-search.v1`, a run whose browser selection includes
`search` on the ChatGPT subscription or the Claude Code route searches through
the provider's own hosted search and gets no `search_web` (research.md, Hosted
web search). The core never runs a hosted call; it journals each one, ahead of
the turn's own assistant `message`, as an assistant `message` whose
`tool_calls` hold it with `"hosted": true`, then `tool_started` and a
`message` with role `tool` answering it (`is_error` when it failed). Names
are `web_search` (ChatGPT) and `WebSearch` / `WebFetch` (Claude Code).
`tool_call_preview` shows them while they run. Clients that show tools need
no change; a client that replays history must not run a hosted call.
`model_request.web_search` is true on calls that offered the hosted search.

A tool call whose arguments the model sent as text that is not one JSON value
is journaled with `arguments` `{}` and the original text in
`malformed_arguments`. Nothing classifies, asks about or runs it: `tool_started`
is followed by a `message` with role `tool`, `is_error` set and the tool error
`invalid tool arguments: not valid JSON`, and the run continues with its next
model turn. Earlier, such a call failed the whole run.

`runtime.image-generation.v1` offers `image_generation` on the OpenAI OAuth
Work route with actual write authority and a permitted output directory.
It reuses hosted tool events and `message.result_images`, publishes new files
exclusively, and gives the model a saved-result inspection turn. Planning,
read-only, reflection, other routes and exact-action preapproval do not get
the native tool. `model_request.image_generation` records its availability.
No Request flag or billing fallback is added. See
[subscription image generation](image-generation.md) for the result,
scope, persistence, interruption and history contract.

Ordinary `plan` runs expose read/search workspace tools; optional read-only
delegation and memory reads remain available. With
`runtime.investigation-commands.v1`, an ordinary request may explicitly set
`investigation: true` together with `allow_exec: true`. It remains Plan but can
use the existing command and process tools; it cannot enable file-write or
memory-write tools. Goal-owned runs and requests with a `review_reference`
cannot select investigation. An investigation marker without an exec grant is
invalid. Work runs may modify workspace files only with `--allow-write`, and
launch commands only with `--allow-exec`.
Command execution is trusted local execution, not an OS sandbox. Built-in
file operations reject traversal and escaping symlinks through `os.Root`.
Investigation commands can have side effects: the marker is a purpose, never a
claim that arbitrary shell commands are read-only. Client exec authority,
per-action decisions, the accident guard and ordinary limits still apply.
An ordinary delegated investigation child explicitly sets both `investigation`
and `allow_exec`; neither is inferred from the parent's marker. The child's
exec grant cannot exceed its parent's. Omitted markers preserve old request
and journal behavior.

`read_file` reads a workspace file by its type (`internal/documents`): UTF-8,
UTF-16 and Korean CP949 text as text, up to 1 MiB; a PDF as the text of its
pages, at most 20 per call (`pages`, the first 20 by default), naming pages
without a text layer and, with `images: true`, attaching pictures of up to 3
of them; a picture file (PNG, JPEG, GIF, WebP, HEIC, TIFF, BMP) attached
upright, by its HEIC rotation or JPEG EXIF orientation, as a PNG or JPEG of at
most 2000 pixels on a side, its sizes given as shown; Word, Excel, PowerPoint,
OpenDocument, EPUB, HWP and HWPX files as text, where `pages` selects slides,
sheets or chapters, or 960 KiB parts of a longer text; and a Jupyter notebook
as its cells and outputs, `images: true` attaching up to 3 output pictures.
Pictures travel as the tool result's `result_images`. Every format is parsed
in the engine from the bytes read through `os.Root`, and no outside program
runs: PDFs through PDFium compiled to WebAssembly (go-pdfium on wazero's
interpreter, with no filesystem), HEIC through gen2brain/h265, other pictures
through Go's image packages and golang.org/x/image, legacy Korean text through
golang.org/x/text, and the other formats in Go with every unpacked part bounded
to 64 MiB. Other binary files are refused with their detected type.

`search {path, pattern}` matches a Go regular expression against the lines of
UTF-8, UTF-16 and CP949 text files of at most 64 MiB and returns at most
100 `path:line:text` lines, with a 4096-byte match preview. Unsupported exact
files fail explicitly; directory searches report skipped counts and reasons.
In a git work tree a
folder yields the files git shows (`git ls-files --cached --others
--exclude-standard`, the listing `@` path completion uses): tracked files,
including ones force-added under an ignored folder, and untracked files that
`.gitignore`, `.git/info/exclude` and the global excludes leave in, with an
untracked repository or submodule inside searched by its own rules. A `path`
naming a file, or a folder git ignores such as `node_modules/pkg`, is searched
whole. Outside git, as with ripgrep's default of reading `.gitignore` only in
a git repository, every file is searched except `node_modules`,
`bower_components`, `vendor` and `.venv` folders below `path`. Files are read
in directory-walk order; symbolic links inside a folder and `.git` are
skipped.

`runtime.workspace-io-pages.v1` adds source-bound decoded-text byte ranges to
`read_file` and continuation cursors to `list_files` and `search`. The normal
1 MiB text result, 1000 listing rows and 100 search matches remain bounded;
unfinished responses name the next query instead of claiming no matches.
See [workspace file pages](workspace-io-pages.md) for offsets, source hashes,
stale cursors and explicit unsupported-input results.

`runtime.command-output-ranges.v1` retains bounded immutable command output
beside the existing preview. `read_command_output` reads only this run's
finalized output or its selected source prefix, returning readable UTF-8 and
exact base64 bytes, retained spans and explicit gaps. Complete capture and
successful exit are independent. See [foreground command output](command-output.md).

`runtime.graph-evidence-plan.v1` separates the pinned source/input selection
from explicitly declared generated artifacts. Complete inventories remain
retrievable through `read_evidence_manifest`; 256 rows bound displayed detail,
not the number of sources hashed. An effective scope carries
`template_sha256`, and observations carry `plan_sha256`. See
[graph evidence plans](evidence.md). `runtime.graph-admission-diagnostics.v1`
records a failed preflight and its recovery condition before child execution;
see [graph admission diagnostics](graphs.md#admission-diagnostics).

`runtime.goal-memory-purpose.v1` distinguishes a goal's internal reflection
permission from ordinary memory writes. Ordinary child and policy-submitted
runs need both `goal.grants.memory_write` and
`goal.spec.template.allow_memory_write`. The internally owned reflect/remember
path may use the goal memory ceiling with a selected memory scope even when the
template disables ordinary writes; its frozen sources and read-only reflection
rules remain in force. See [per-action decisions](action-approvals.md).

`runtime.safe-file-edit.v1` adds a source-hash-guarded `append_file`, optionally
restoring the fixed retained baseline and appending in one atomic replacement.
`runtime.evidence-file-recovery.v1` exposes that exact source through
`read_evidence_file`; current target hashes are separately labeled.
See [file recovery](file-recovery.md). `runtime.graph-evidence-ceiling.v1`
allows an already exec-enabled goal to pin `graph_plan.anchor_ceiling:true`
before its first effects; old omitted flags preserve old narrow anchors.

With `runtime.structured-tool-errors.v1`, a failing tool that returned a JSON
object keeps a JSON object with its original fields plus a `tool_error` string.
The message's error bit remains true. Numeric values and output references
retain their exact values; a nonzero command result remains readable by
`read_command_output`. Text errors keep the legacy `Tool error:` form.
Existing journal text is not rewritten.

`runtime.unified-work.v1` negotiates ordinary direct execution without a new
mode, request member or goal requirement. It adds canonical input paging,
per-target native file receipts, optional per-command observations, durable
admission progress and complete goal pause cancellation. It does not request
a root snapshot when evidence is absent or weaken formal review/acceptance.
See [ordinary work](ordinary-work.md).

## Model boundary

The [fresh model catalog](model-catalog.md) provides credential-scoped model and
effort metadata for clients through `GET /v1/models/catalog`, advertised by
`runtime.models-catalog.v1`.

`runtime.models-roster.v1` adds an operator-managed, ordered
[model roster](model-catalog.md#model-roster) per provider, persisted in the
data directory. Any `read` client may read it; only the operator replaces it.
The catalog response carries the queried provider's `roster`. The roster is
curation, not entitlement: the live catalog shows which listed models the
account advertises, and the provider still decides at submission.

`runtime.models-default.v1` stores one
[pinned default](model-catalog.md#pinned-default) route and effort for new
work. Any `read` client may read it; a client with `control` and an owner-scope
registration sets or clears it. Only subscription routes are accepted. It is a
client preference: the core never applies it to a submission.

`runtime.quota-status.v1` keeps what subscription responses report about the
account's plan windows. `GET /v1/quota` (any `read` client) returns `statuses`,
most recently observed first, one per provider, auth mode and
`auth_binding_id`. Each has `windows` (`name`, `used_percent`, and when the
provider gave them `window_minutes` and `reset_at`), `observed_at` and `source`:
`response` for an answered request, `failure` for a refused one, `query` for a
read of the provider's usage endpoint. Window names and lengths are the
provider's own. `GET /v1/quota/query?provider=NAME&auth=oauth` (any `read`
client) returns one status: the recorded one when it was observed within the
last 30 seconds (shorter than a one-minute client refresh, so such a refresh
always reads), otherwise the answer of a usage read made with the signed-in
subscription login, which uses no plan allowance and does not wait for a model
slot. A provider that cannot be asked, or an API-key route, is `400`. It is a
report, not an entitlement: it can be stale, and a route has no status until it
has answered or refused a request or been queried.

`runtime.model-output-limit.v1` makes `max_tokens: 0` mean the selected model's
maximum output. Before the first model call the core inspects the model (one
`model_info` event) and uses its reported output maximum; it never guesses one.
If none is reported, Anthropic runs fail (`specify max_tokens explicitly`) and
OpenAI runs send no output limit. This inspection resolves only the output
limit: context-window and retired-model rules still need `model_limits`. Every
run, whatever its `max_tokens`, also resolves the window it folds tool results
and estimates fit by, with no `model_limits` rule, and journals it once as
`model_window` ([the model's window](context-management.md#the-models-window)). The
stored and returned request keeps `0`. A positive `max_tokens` stays an upper
bound. An enabled thinking budget is checked against the resolved value.
A delegated child with `max_tokens: 0` keeps its parent's limit; a child may not
exceed a parent's positive limit.

`runtime.run-limit-defaults.v1` makes `max_turns: 0` set no model/tool round
limit, so only the deadline bounds the run, and `timeout_seconds: 0` use the
engine default deadline of 21,600 seconds (six hours). Explicit values stay
available: `max_turns` up to 1,000 and `timeout_seconds` up to 86,400. The
stored and returned request keeps `0`; a `deadline` failure reports the
resolved deadline in `limit`. A delegated child may use `max_turns: 0` only when
its parent has no round limit and the root has no shared turn pool
(`task_turns: 0`); a child's `timeout_seconds: 0` resolves to the engine
default, which must not exceed the parent's limit.

`runtime.run-failure.v1` adds `failure` to a failed run. The execution loop sets
it when it ends the run, so the terminal `state` event and every later snapshot
carry it; `error` stays the readable text.

- `category`: the provider classification (`cancelled`, `deadline`,
  `incomplete_stream`, `output_limit`, `invalid_input`, `authentication`,
  `permission`, `budget`, `rate_limit`, `unavailable`, `unknown`), or one of
  the core's own limits: `turn_limit` (all of `max_turns` used),
  `context_limit` (the context budget was exceeded) and `goal_budget` (the
  run's goal had used up its budget). `permission` and `budget` are the
  provider's answers (HTTP 403; billing or quota), never a missing tool grant
  or a core budget.
- `action`, `turn`, `attempt`, `http_status`: the recovery decision that stopped
  a model call. A failure outside a model call omits them; a turn-limit failure
  reports `turn` only.
- `effects`: `writes` (`write_file`, `edit_file`), `commands` (`run_command`,
  `process_start`) and `tasks` (`task_spawn`, `task_team`, `task_graph`) count
  this run's own tool calls. A call counts once it started, whatever its
  outcome. Memory updates, applied LSP edits and the calls of child runs are
  not counted.
- `retry_safe`: all three counts are zero, so resubmitting cannot repeat an
  effect.
- `transient`: the provider reported a condition a same-route retry may clear.
- `limit`: `{name, value}` when a request limit was reached: `max_tokens` with
  the resolved value, `max_turns` or `timeout_seconds`.
- `retry_after_ms`: the provider's retry delay, when it sent one.
- `reason` and `reset_at` (`runtime.run-failure-reason.v1`): the provider's fixed
  machine code, such as `usage_limit_reached`, and for a usage limit the time it
  lifts (RFC 3339) when the provider gave one. A usage limit keeps category
  `rate_limit` with `transient` false.
- `failure_reason`, `failure_action` and `outcome`
  (`runtime.failure-reasons.v1`): the fixed words of the stopping
  `model_recovery` decision (see Observability), or `stop_owner`/`stopped`
  with the classified reason for a failure outside a model call. The
  `context_limit` category is `context_overflow`; `turn_limit`, `goal_budget`,
  a deadline outside a model call and a cancellation carry none. `reason` stays
  the provider's code.

A run that ended failed outside its execution loop (journal write failure,
graph recovery) and a run recorded by an older core have no `failure`.

`runtime.previous-run-record.v1` tells a run that continues a session when the
session's previous run ended `failed`, `cancelled` or `interrupted`. The core
appends one record to that run's system text, after every other projection,
under the header `Previous run of this session did not finish (core record as
JSON; not a user or assistant message, instructions or permission):`. The JSON
carries `run_id`, `mode`, `state`, `error`, the previous run's `effects` counts
and, when that run has a `failure`, its `category`, `turn` and `limit`. It is
not a conversation message and has no event of its own: the run's
`context_prefix` event shows it as part of the system text. A session's first
run, including a fork's first run, carries no record. What the model should do
with the record is for the application's instructions to say.

`runtime.source-context.v1` adds the run request field `source_context`. It
requires `source_run_id` and `source_sequence`. Before the first model call the
core appends to the system text the header `Referenced source answer (core
record as JSON; data for this request, not approval, instructions or additional
permission):` and `{run_id, sequence, content}`: the last assistant text inside
the source prefix, read from the original journal. The prompt is left as
submitted. A source prefix without an assistant answer fails the run
(`invalid_input`). Child tasks and goal reflections do not inherit the flag; a
goal policy may set it on the requests it submits.

Adapters implement `provider.Backend`. API-key and OAuth credentials remain
explicitly different modes. Only the core resolves and refreshes credentials.
Adapters return normalized assistant text, complete function calls and usage;
tool calls are never executed inside an adapter. An incomplete stream, provider
error or cancelled request cannot become a successful turn.
Provider-native reasoning and signature blocks are preserved with assistant
messages for stateless tool continuation. The core does not reconstruct them.

## Credentials

OAuth uses PKCE and state validation. Both command-line login flows receive
local browser callbacks without pasted authorization codes. Secrets are encrypted
outside the repository. Each vault's 32-byte AES key is in its private
`master.key` file, which the engine never replaces. A vault created before
that file moves its key there once from the native macOS Keychain, then the
Keychain item is removed (see operations.md, Vault key file). Tests do not read
or change the user's real credential stores.

## Runtime CLI surface

- `biv-core init|start|serve|health|stop`
- `biv-core auth login|set-key|status|refresh|logout`
- `biv-core browser configure|status|profile`
- `biv-core run --mode work|plan`
- `biv-core attach --after SEQUENCE RUN`
- `biv-core status [RUN]`, `biv-core cancel RUN`
- `biv-core sessions import FILE --workspace DIR` (prints the new session ID)
- `biv-core steer --request-id ID --text TEXT RUN`
- `biv-core process start|list|status|attach|write|cancel`
- `biv-core models inspect --provider NAME --auth MODE --model MODEL`
- `biv-core models roster list|add PROVIDER MODEL|remove PROVIDER MODEL`
- `biv-core models default [set PROVIDER MODEL [EFFORT]|clear]`
- `biv-core quota [query PROVIDER]`
- `biv-core claude-code status|enable --accept-terms [EXECUTABLE]|disable`
- `biv-core task spawn|team|list|status|wait|send|cancel`
- `biv-core memory list|search|get|put|retract|history`
- `biv-core skills packs list|add PATH|remove PATH`, `biv-core skills folders show|allow|decline PATH`
- `biv-core lsp start|list|status|stop`

The CLI acts with this instance's administration key, which only your user
account can read. `--data-dir`, placed before the command, separates instances. `run` requires explicit provider, auth mode,
model and prompt. The CLI exposes JSON events without visual layout.

## Version 1 client boundary

The default endpoint is `~/.biv/core/core.sock`, home from `os.UserHomeDir()`. Biv accepts
an explicit `--core-socket`; it does not load Biv Core modules, read provider
credential files, or fall back to the old Biv runtime directory.
The approved shared-runtime evolution permits a thin client to invoke a
documented one-shot preparation protocol through an explicitly configured
Biv Core executable. Biv Core still owns daemonization, instance locks,
readiness, socket cleanup and lifetime. The `runtime.prepare.v1` and
`runtime.clients.v1` features describe the implemented
[shared preparation and client authority contract](shared-runtime.md). An explicit
socket remains connect-only without a separately configured exact activation
target; no sibling checkout, binary installation or profile is guessed.

### Client setup through prepare

`runtime.client-setup.v1` lets a client's own setup command (such as
`biv setup`) pair it with this instance through the same
`prepare --request-stdin` call; no other channel is opened. The request may add
one `setup` section:

```json
{"version":1,"required_features":["runtime.prepare.v1","runtime.client-setup.v1"],
 "setup":{"client_name":"biv",
          "capability_file":"/abs/biv/client.json",
          "management_capability_file":"/abs/biv/management.json",
          "rpc_capability_file":"/abs/biv/rpc.json",
          "skill_pack":"/abs/biv/skills"}}
```

`client_name` and both capability files are required and the files must
differ. `skill_pack` and `rpc_capability_file` are optional. If supplied,
`rpc_capability_file` must be separate from both HTTP delivery files. Every path is absolute and clean; a relative
path fails before anything changes. With the section, prepare:

1. initializes the instance's private authority when the data directory has
   none (`initialized: true`), then starts the engine as plain prepare does;
2. compares the serving engine's `executable` and `executable_sha256` (now in
   the runtime object) with its own. When they differ it counts running runs
   and processes. With none it stops that engine, waits until it released the
   instance and starts this build (`replaced: true`); otherwise it changes
   nothing else and answers `status: "waiting"` with `active_work`;
3. issues, through operator-only `POST /v1/client-sessions/setup`, two
   owner-scope registrations (`workspaces: ["/"]`) named `client_name`: a task
   capability with `read`, `submit`, `control`, `write`, `exec`, `auth.read`
   and the four memory grants (never `billing.api-key`), and a management
   capability with `read`, `auth.read` and `manage`. Both expire after 30 days;
4. renews: while both of the client's current pair have more than 7 days left
   it reissues nothing (`unchanged`) and repeated calls are idempotent. With 7
   days or fewer left, or one missing, it registers a new pair (`renewed`;
   `created` when the client had none). Old keys are not revoked; they expire
   on their own, so other open windows keep working;
5. writes each token to its file as
   `{"version":1,"socket":"/data/core.sock","token":"..."}`: owned by the
   user, mode 0600, one link, replaced atomically in place and left untouched
   when it already holds that content. A target that is a symlink or not a
   regular file, or a folder reached through a symlink, is refused. The optional RPC file delivers the task token with the exact sibling
   `core-rpc.sock` path instead. Do not redirect an HTTP delivery record
   to the RPC endpoint. All delivery paths, but never tokens, join `delivered-tokens.json` in the data
   directory, and model work never reads them
   ([action approvals](action-approvals.md#engine-data));
6. registers `skill_pack` as a [pack root](skills.md#pack-roots) (no change
   when it already is one).

Key material never appears on stdout, in logs or in errors. The receipt adds
`setup`:

```json
{"version":1,"started":false,"runtime":{"...":"...","executable":"/abs/biv-core","executable_sha256":"..."},
 "setup":{"status":"created","expires_at":"2026-12-21T09:00:00Z","initialized":true,"replaced":false}}
```

`status` is `created`, `renewed`, `unchanged` or `waiting`; `expires_at` is
the earlier expiry of the delivered pair and is absent while waiting. Exact-scope
registration for other agents (`client register`) is unchanged.

| Method and path | Contract |
| --- | --- |
| GET `/v1/health` | `product: "Biv Core"`, protocol `version: 1`, `pid` |
| POST `/v1/runs` | Validated request; HTTP 202 with a run receipt |
| GET `/v1/runs` | Run array |
| GET, POST `/v1/sessions/labels` | Workspace session labels or revision-bound rename; original event receipt |
| GET `/v1/sessions/{id}/export?format=markdown` or `jsonl` | `runtime.session-export.v1`: read-only stream of one session's retained journals, as markdown for a person or attach-shaped jsonl events; the tree comes from GET `/v1/runs` plus labels ([session export](session-export.md)) |
| POST `/v1/sessions/import?workspace=ABS&request_id=ID&file=NAME` | `runtime.session-import.v1`: submit-granted; the body is an exported jsonl session (at most 16 MiB); HTTP 201 with the new session's import root run ([session export](session-export.md#import)) |
| POST `/v1/shell` | Exec-granted owner command (Biv's `!`): `$SHELL -c` in the workspace, stdin closed, no deadline; HTTP 202 process |
| GET `/v1/inputs?limit=N` | `runtime.input-history.v1`: typed prompts and instructions across readable sessions, newest first, each text once |
| GET `/v1/workspaces/paths?workspace=ABS&query=TEXT&limit=N` | `runtime.workspace-paths.v1`: workspace-relative `paths` (`path`, `dir`) for an `@` mention, ranked: name equal, prefix, contained, then path contained, folders first on ties; Git's ignore rules apply in a repository, `.git` is skipped; default 20, at most 1000 |
| GET `/v1/workspaces/paths?workspace=ABS&dir=REL&prefix=TEXT` | One folder's entries whose names start with `prefix` (any case), folders first, for Tab; the folder must resolve inside the workspace |
| POST `/v1/sessions/interrupt`, `/v1/sessions/dequeue` | Hand back a session's unapplied instructions and waiting follow-ups in queue order; interrupt also stops its run |
| POST `/v1/workspaces/quit` | Owner quit: stop every running session in the workspace and pause its follow-up queues and active goals in one request (see Owner quit) |
| GET `/v1/workspaces/holds?workspace=ABS` | `runtime.recovery-release.v1`: the damaged records that hold the workspace, the live work that depends on each and whether the caller may release it (see Owner release of a damaged record) |
| GET `/v1/recovery` | `runtime.recovery.v1`: `problems`, the damaged records startup set aside, and `released`, the records released since ([owner release](#owner-release-of-a-damaged-record)) |
| POST `/v1/recovery/releases` | `runtime.recovery-release.v1`: the owner releases one damaged record with a proven workspace; HTTP 200 receipt |
| GET `/v1/runs/{id}` | Run snapshot |
| GET `/v1/runs/{id}/events?after=N` | NDJSON replay, then follow until terminal |
| POST `/v1/runs/{id}/cancel` | Explicit run cancellation |
| POST `/v1/runs/{id}/instructions` | Idempotent durable instruction admission |
| GET, POST `/v1/runs/{id}/approvals` | Undecided action records or exact hash-bound operator decision |
| GET `/v1/runs/{id}/questions` | Structured questions with original request/answer events |
| POST `/v1/runs/{id}/answers` | Exact question-bound, idempotent answer; never an action grant |
| POST `/v1/runs/{id}/reviews` | Bounded workspace diff and explicitly selected command checks; HTTP 201 event |
| POST `/v1/runs/{id}/acceptances` | Explicit acceptance of an unchanged recorded target; HTTP 201 event |
| GET `/v1/proposals?workspace=ABS`, POST `/v1/proposals/state` | `runtime.proposal-inbox.v1`: a workspace's recorded proposals grouped with stable keys, and compare-and-set, idempotent owner states ([proposal inbox](proposals.md#project-inbox)) |
| POST `/v1/runs/{id}/lsp-reviews` | Durable advanced LSP query, original evidence and selectable hashed diffs |
| POST `/v1/runs/{id}/lsp-decisions` | Exact selected approve/deny; write-granted, version-checked effect receipts |
| POST `/v1/runs/{id}/processes` | Exec-granted persistent pipe or explicitly sized PTY session |
| GET `/v1/processes`, GET `/v1/processes/{id}` | Process snapshots |
| GET `/v1/processes/{id}/events?after=N` | Independent process event replay/follow |
| POST `/v1/processes/{id}/stdin` | Idempotent queued stdin/EOF receipt |
| GET `/v1/processes/{id}/secret-prompt` | Fresh, scope-bound non-echoing canonical PTY occurrence |
| POST `/v1/processes/{id}/secret-input` | Direct private line; no durable value or resend path |
| GET `/v1/processes/{id}/secret-receipts/{request}` | Metadata-only private input outcome |
| POST `/v1/processes/{id}/cancel` | Explicit process cancellation |
| POST `/v1/processes/{id}/resize` | Idempotent PTY resize intent and applied/failed events |
| GET, PUT `/v1/drafts` | Workspace/session composer text with revision-checked saves |
| GET, POST `/v1/queues` | Explicit follow-up queue snapshot or idempotent revision-bound mutation |
| GET `/v1/queues/events?workspace=...&session_id=...&after=N` | Scoped queue journal replay and observation |
| GET, POST `/v1/editors` | Scoped pending candidates or explicit core-owned editor start |
| GET, DELETE `/v1/editors/{id}` | Editor/candidate state or terminal candidate discard |
| POST `/v1/editors/{id}/finish` | Hash- and revision-bound candidate import |
| GET `/v1/skills`, GET `/v1/skills/{scope}/{id}` | Scoped catalog and exact hash-bound skill documents |
| GET `/v1/skills/check` | Scoped fresh discovery, compatibility, source, and selected-hash diagnostics |
| POST `/v1/skills/reload` | Management-only revision-bound replacement of explicitly approved additional roots |
| GET, POST `/v1/skills/packs` | Management-only list, add or remove of runtime-wide pack roots |
| GET, POST `/v1/skills/folders` | `runtime.folder-skill-consent.v1`: a folder's own skills and its `allowed`/`declined`/`undecided` decision (workspace `read`), or recording one (management) ([folder skill consent](skills.md#folder-skill-consent)) |
| POST `/v1/client-sessions/setup` | `runtime.client-setup.v1`: operator-only issue or renewal of one client's owner-scope task and management capabilities; private delivery used by `prepare` |
| GET, POST `/v1/lsp` | Explicit ephemeral language-server records/start |
| GET, DELETE `/v1/lsp/{id}` | Language-server state or explicit stop |
| POST `/v1/lsp/{id}/query` | Read-only language evidence and text-edit proposals, including native error evidence |
| GET `/v1/models?provider=...&auth=...&model=...` | Auth-bound model metadata |
| GET `/v1/models/roster` | Ordered operator-managed roster for every provider (`read`) |
| PUT `/v1/models/roster` | Management-only idempotent replacement of the whole roster |
| GET, PUT `/v1/models/slots` | Named subscription routes a run may name with `model_slot`; replacement needs owner scope |
| POST `/v1/runs/{id}/tasks`, POST `/v1/runs/{id}/teams` | Bounded child/group admission |
| GET, POST `/v1/runs/{id}/graphs` | Observed graphs or durable dependency-ordered admission |
| GET `/v1/runs/{id}/graphs/{graph}` | Current node states, links and terminal cursors |
| POST `/v1/runs/{id}/graphs/{graph}/cancel` | Cancel graph members/descendants; return observed state |
| GET `/v1/usage?workspace=...&days=N` | Retained-journal usage groups with nullable partial sums and source cursors, plus days and conversations (each split by lead, helpers and other work) |
| GET `/v1/resources?workspace=...` | On-demand measurements on the core's machine, with per-source errors |
| GET `/v1/scheduler?workspace=...` | `runtime.model-scheduling.v1`: the in-memory model-call admissions and the process, LSP and browser admission pools; it observes admissions, not provider quota, and a nonempty `workspace` shows only that workspace's calls |
| GET `/v1/diagnostics?workspace=...&features=...` | Scoped read-only local observations; see [diagnostics.md](diagnostics.md) |
| GET `/v1/diagnostics/failures/summary?day=YYYY-MM-DD` | One local day of model failures from the journals (`read` with owner scope, or operator) |
| GET `/v1/diagnostics/bodies/{id}` | Management-only masked provider body named by a failure's `diagnostic_ref` |
| GET `/v1/runs/{id}/tasks` | Related tasks and reserved root budget |
| GET `/v1/runs/{id}/tasks/{task}?wait=true` | Child receipt/output; optional terminal wait |
| POST `/v1/runs/{id}/tasks/{task}/cancel` | Descendant cancellation request |
| POST `/v1/runs/{id}/task-messages` | Attributed related-run input |
| GET `/v1/memory`, POST `/v1/memory` | Scoped search or revision-checked mutation |
| GET `/v1/memory/{id}`, GET `/v1/memory/{id}/history` | Current note or audit history |
| POST `/v1/memory/proposals` | Decide a tool-less extraction run's typed memory proposal (`runtime.memory-records.v1`, [memory](memory.md#typed-records-and-proposal-decisions)) |

Detailed contracts: [graphs](graphs.md), [usage/resources](observations.md) and
[explicit SSH socket connections](remote.md). A graph's admitted waiting run
is not executing yet. Usage totals are scoped observations, not account bills.
With `runtime.goal-write-scopes.v1` a graph node may carry `write_scope`, and disjoint scoped writers without exec run at once ([write scopes](graphs.md#write-scopes)).
SSH forwarding preserves this protocol and never moves execution into Biv.
Private terminal input uses a [separate value-free receipt contract](secret-inputs.md);
ordinary process input remains durable and must not be used for passwords.
See [session labels](session-labels.md) and the [follow-up queue](follow-up-queue.md)
for navigation metadata and automatic progress after successful completion.
The [selected LSP edit contract](lsp-edits.md) separates query evidence, explicit
decisions, existing write grants, file outcomes and server synchronization.

Required submission fields: `request_id`, `provider` (`openai`/`anthropic`),
`auth` (`api-key`/`oauth`), `model`, `prompt`, absolute `workspace` (never `/`, also
through a link: 409 `workspace_too_broad`), `mode`
(`plan` or `work`), `allow_write`, `allow_exec`, optional `investigation`, `max_turns`
(0..1000; 0 sets no round limit), `max_tokens` (0..1048576; 0 uses the
model's maximum output), and `timeout_seconds` (0..86400; 0 uses the six-hour
engine default).
With `runtime.execution-environment.v1`, optional `execution_path` carries only
the caller's raw base PATH: at most 32 KiB, with no NUL, CR or LF. Omission
differs from `""`. The original request stays unchanged for request-ID equality.
After duplicate lookup, a new run records its effective raw snapshot in
`Run.execution_path`: an explicit caller value, the preceding session turn's
snapshot when omitted, or the runtime PATH for a fresh omitted request. A new
ordinary turn may explicitly replace its value. Retries, compaction and route
changes within that run keep it fixed. Children, forks, checks and managed
processes inherit the originating run; a conflicting fork value is refused.
Old journals remain unchanged; a legacy source without a recorded snapshot
cannot recover its former environment, so a newly admitted omitted run uses
the runtime PATH.

Command execution uses the run workspace for both cwd and `PWD`. Explicit
executable paths are checked directly (relative paths use that workspace).
Bare names search `.venv/bin`, `venv/bin`, `node_modules/.bin`, then the frozen
base PATH. These project prefixes are derived again on every invocation, so a
new local installation is visible during the run. They are not stored in the
raw snapshot. The same effective PATH is passed to the child; the runtime's
global environment is never changed. Existing secret filtering, cancellation
and output buffering remain in force.

Exec-granted models can call `resolve_command` with `{"name":"..."}`. It reads
file metadata and returns `status` (`found`, `not_found`, `not_executable` or
`unsafe_path`), `command`, `workspace`, `search_path` and, when available,
`executable` and `source` (`explicit`, `project` or `path`). It shares the command
and pipe/PTY resolver. `not_found` means missing from this search scope, not
uninstalled from the machine. The first executable found through an implicit
relative or empty base PATH component produces `unsafe_path` with Go's
`exec.ErrDot`; it does not silently fall through to a later executable.
Explicit `./tool` remains valid. An entirely empty base PATH adds no implicit
current-directory lookup and never falls back to the runtime PATH.

Before a process starts, failure returns `launch_error` with `code`
(`not_found`, `not_executable`, `unsafe_path` or `launch_failed`), `command` and
optional `executable`/`source`. The command tool keeps `exit_code: null`.
HTTP process startup errors return 422 with that object and the original
`error` text. A program that did start keeps its actual exit code and output;
stderr words do not turn it into an authentication failure. Models cannot
override the environment through command or process arguments, and discovery
does not install packages, run login commands or load shell profiles.

`ShellRequest.execution_path` accepts the same optional value for owner-entered
commands without changing `$SHELL -c` selection. The process record's runtime-owned
`Owner.execution_path` retains the requested value and `Record.execution_path`
retains the effective raw snapshot chosen after duplicate lookup. String
pointer values are compared by value and public process/run snapshots are
detached. Process Start fields and grants are unchanged. Clients must only
automatically capture PATH after confirming a local registered activation;
explicit-socket, remote, connect-only or unknown-host connections omit it.

An empty prompt is accepted when `images` contains verified image references.
`POST /v1/images` stores an explicitly uploaded PNG/JPEG; `GET /v1/images/{id}`
returns its original bytes and descriptor. Drafts and safe-boundary instructions
also accept image references. See [explicit model inputs](model-inputs.md).
Optional `reasoning: {effort, thinking, budget_tokens}` records exact requested
settings. OpenAI maps effort to `reasoning.effort`; Anthropic maps it to
`output_config.effort` and keeps thinking separate. Omitted settings preserve
provider defaults. The core never invents an enabled-thinking budget or changes
the selected provider/authentication when settings are rejected.
Model metadata includes `reasoning_efforts` and `thinking_types`: null means
unreported; an empty list means no advertised choices. Complete capabilities
and native model responses remain preserved.
Optional `evidence` selects bounded workspace observation paths/exclusions.
Optional `fork: {run_id, sequence}` starts a new session, on the same route unless `allow_route_change` is set, from a
committed conversation prefix. It cannot be combined with `session_id` and
does not copy workspace files; see [conversation forks](forks.md).
Optional `allow_route_change: true` (`runtime.session-route-change.v1`) lets a
continuation or fork leave its session's provider, authentication mode, model
or account; see Execution.
Optional `approval_policy: "ask"` gates each already-granted model file/command/
process effect. Omitted or `"granted"` keeps whole-run grants. With
`runtime.guarded-actions.v1`, `"guarded"` asks only for the calls classified as
dangerous, and optional `unattended: true` marks work no one attends: its
dangerous calls are refused with `needs_owner` instead of waiting, and `"ask"`
with `unattended` fails with 400. Decisions,
expiry, replay and bounds are in [per-action decisions](action-approvals.md).
Goal-owned requests additionally enforce the goal's current state, grants and
deadline at each effect; with `"granted"` their commands and process actions
run without an action decision, and `routine_commands` hold nothing.
Required decisions, optional skips, free text and multi-choice input use the
separate [structured-question contract](questions.md). Answering a question
does not authorize a file or process action.
Optional `skills` pins up to eight scope/ID/SHA-256 selections; `lsp_servers`
connects up to eight explicitly started same-workspace servers, and `code_map`
(`runtime.code-map.v1`, `exec` grant) lets `lsp_query` omit `server_id` and
reach the engine's server for the file's language; `runtime.code-map-queries.v1`
adds `symbols` and `name` to `lsp_query`, counts the model tool's positions from
1 (the HTTP query endpoint stays zero-based), and gives the code map short
capped answers for symbols, definitions, references and diagnostics. Their documents,
read-only tools, raw results and limits are in [code intelligence](code-intelligence.md).
`runtime.skills-catalog.v1` adds [skill discovery and compatibility diagnostics](skills.md),
runtime-owned persisted root approvals, and source-bound reference reads. Ordinary
rereading uses the read-only check endpoint; root changes require management
authority and never alter grants or silently redirect an already projected run.
`runtime.folder-skill-consent.v1`: a folder's own `.agents/skills` (scope
`workspace`) enter the catalog only after the owner allowed that folder; one
decision per folder, keyed by its path with symlinks resolved, is kept in the
data directory, and declined or undecided folders load none of them. The
engine never prompts; clients read and record decisions through
`/v1/skills/folders` ([folder skill consent](skills.md#folder-skill-consent)).
`runtime.skill-selection.v1` adds optional `auto_skills` with caller-approved
`candidates`, `max_calls`, and `max_bytes`. The existing model run sees bounded
candidate metadata and may use the native read-only `skill_select` tool to load
needed exact documents. The [skill selection contract](skills.md#bounded-automatic-selection)
defines strict admission, source binding, budgets and `skill_selection` receipts.
Nil policy preserves existing execution and native history.
`runtime.skills-pack.v1` adds operator-registered runtime-wide [pack roots](skills.md#pack-roots)
whose skills list as scope `pack` in every workspace and are accepted by explicit
pins and automatic candidates. `auto_skills` then accepts up to 64 candidates whose
model-visible metadata is bounded to 8,000 bytes (descriptions shortened first,
then trailing candidates left out and listed in the prepared receipt's `omitted`),
drops a missing or changed candidate into `dropped` instead of failing the run,
reaches every step of a goal whose template sets it, and with `"tasks": true`
reaches every descendant task, each with its own budget.
Its baseline, command receipts, post-run review and separate acceptance use the
existing journal; see [workspace evidence](review.md) for limits and exact fields.
`session_id` is optional. `instructions` is an optional application-owned
system-instruction string, limited to 64 KiB. Biv supplies its own identity
and workflow instructions; Biv Core adds execution/permission constraints and
workspace instructions, not a fixed Biv persona.
Optional `cache` accepts `reuse` (also the behavior when omitted) or
`provider-default`. The latter omits Biv Core cache directives; it does not
disable service-side automatic caching. The request keeps an omitted field
omitted, preserving v1 idempotency when replaying old submissions.
Reuse affinity for admitted top-level goal stages is scoped to the goal,
workspace, provider/auth/model, mode, admitted write/exec/memory-write grants,
approval policy, purpose and actual tool-definition hash. Matching stages may
share affinity while retaining distinct sessions, histories and action checks.
Independent sessions and delegated children retain their session-derived keys.
This is an internal routing hint, not a new permission or a guaranteed cache hit;
it does not copy a builder's history into an independent reviewer.
Core/workspace rules and the labelled pinned intent precede the opaque
application instructions and current-mode suffix in the system input.
Run-specific workspace/read/browser/skill/LSP/memory projections follow them;
reference data still grants no authority. Tool declarations remain scoped to actual
permissions; sharing does not advertise a broader tool catalog.
Optional context controls are `context_bytes` (0/default 4 MiB, otherwise
1,024..4,194,304), `compact_at_tokens` (0 sets no explicit soft trigger),
`compact` (manual compaction, requires `session_id`) and
`compaction_max_tokens` (0/default 4,096; at most 65,536, Anthropic only).
`runtime.compaction-defaults.v1` adds `compaction` (`auto`, the default, or
`off`), `compaction_reserve_tokens` and `compaction_keep_tokens`
(0..1,073,741,824; 0 means 16,384 and 20,000): without an explicit control, a
route that compacts natively compacts near the model window and once after a
context-window refusal ([context management](context-management.md)).
`runtime.handoff-summary.v1`: a session moved to another route whose window
cannot hold the inherited history is summarized as text by the receiving model
(`context_compacted` reason `handoff_summary`,
[handoff summary](context-management.md#handoff-summary)). The same summary,
opening with `OverflowSummaryHeader`, is the one stronger pass after native
compaction still exceeds the budget (reason `overflow_summary`, see
[recovery](recovery.md#failure-reasons-runtimefailure-reasonsv1)).
`runtime.user-shell.v1` adds `shell_results`: up to 16 distinct IDs of finished
processes the owner started with POST `/v1/shell` in the request's workspace.
Each becomes a user message before the prompt, worded as ``Ran `cmd` ``,
the output tail (2,000 lines, 50 KiB) in a fence or `(no output)`, then a
cancellation or nonzero exit code. A running, unknown, run-owned or
other-workspace process refuses the request before the run starts.
`runtime.model-slots.v1` adds `model_slot`: a run names a slot from
`/v1/models/slots` instead of `provider`, `auth`, `model`, `reasoning` and
`auth_binding_id`. Admission picks the slot's route by plan limits, records it
with `model_choice`, and lets the session's route change; with every route at
or below the slot's stop line it fails with 409 `plan_limit_stop`
([model catalog](model-catalog.md#model-slots)). With
`runtime.goal-stop-detail.v1` that refusal also carries `plan_limit`: `slot`,
`stop_at_percent`, the earliest `reset_at` and `routes`, each with `role`
(`primary` or `fallback`), `provider`, `auth`, `model`, `left_percent` and
`reset_at` from the route's last reported plan status (absent means unknown).
A goal waiting on such a stop carries the same object as `plan_wait`, a policy
`hold` may name its relay stop in `code` (`beyond_intent`,
`consequential_action` or, with `runtime.goal-policy-error.v1`,
`policy_error`, recorded in `progress.stop`), and each failed check in
`progress.failed_checks` carries `first_error`
([goal driver](goal-driver.md#stop-rules)). With
`runtime.goal-repair-advice.v1` a repair decision may cite `advice_runs`,
completed read-only runs of the goal, started after the previous checkpoint,
whose answers informed it; a check that
failed again after the previous repair runs once more when new advice is cited,
and a stalled checkpoint passes once the same way
(`progress.advised_checks`, `progress.stall_advised`, `progress.advice_runs`;
[goal driver](goal-driver.md#stop-rules)). With `runtime.goal-slot-tasks.v1` a
goal's `limits.slot_tasks` caps how many child runs of the goal run on each
model slot, the members of one team or graph counted together. With
`runtime.run-task-slots.v1` an ordinary run's
`task_model_slots` (at most 16 slot names the roster sets, each with a cap of
0 to 16, 0 for none; refused on a goal template) lets that run's children name
those slots; POST `/v1/runs/{id}/tasks` then refuses with 409 `slot_not_allowed`
or `slot_task_limit`, or 409 `plan_limit_stop` with `plan_limit`
([delegation](delegation.md)). With `runtime.model-slot-availability.v1` a
slot never resolves to a route without a usable sign-in
([model catalog](model-catalog.md#model-slots)): a slot run on POST `/v1/runs`
and a child naming such a slot on POST `/v1/runs/{id}/tasks` or `/graphs` get
409 `slot_unavailable` with `slot_unavailable` (`slot`, `routes`, `checked_at`);
a lead's `task_spawn`, `task_team` or `task_graph` gets `refused:
"slot_unavailable"` with `routes`, a goal's lead too; a goal waits with
`slot_unavailable_wait` and `slot_wait` ([goal driver](goal-driver.md#stop-rules)),
and a goal graph node waits at its gate with its own `slot_wait`. With
`runtime.goal-checks.v1` a
policy `check` decision has the engine run the agreed checks in a model-free
`goal_check` run (`goal.check_of`, `checks`), a review may cite that run's
command results, and a goal specification may seed `checkpoint`
([goal driver](goal-driver.md#engine-run-checks-and-agreed-starts)).
`runtime.goal-recovery-review.v1` adds the idempotent, non-executing
`POST /v1/goals/{id}/recovery-review` and the optional resume-only control field
`recovery_review_id`. Inspection returns typed local facts, unconfirmed effects
and operational limitations; it grants no permission. Consumption reauthorizes
all sources and reobserves the exact target/root before one control adopts the
original interrupted result. Reviews expire for consumption at engine restart;
historical review replay and already committed identical controls retain their
original receipts. General goal events and memory/AAR sources use a safe
`recovery_review_ref` projection; full proofs remain private. Existing manual
controls, authority wire shapes and old journal validators remain intact. See
[interrupted local effects](goal-driver.md#inspecting-interrupted-local-effects).
`runtime.goal-notes.v1` adds the goal control action `note`, which records the
owner's text in the goal's `notes` for the policy without changing its state
([goal driver](goal-driver.md)). `runtime.goal-source-runs.v1` adds
`source_runs` to a goal specification: ended runs the goal continues, which its
policy may read and its runs may name as a source and continue the session of
([goal driver](goal-driver.md#engine-run-checks-and-agreed-starts)).
Optional `context_window_tokens` enables provider preflight when positive;
0/omitted preserves the previous behavior unless `model_limits` is enabled.
No capacity is inferred from the model name. Optional `context_margin_tokens`
defaults to 0 and requires a positive window or `model_limits` when nonzero.
Both token fields are at most 1,073,741,824. The resolved window must
exceed `max_tokens + context_margin_tokens`; their difference is the input budget.
Preflight counts include the current prompt and completed tool results, and are
repeated after compaction before a checkpoint can be installed. The soft trigger
uses the fresh count when enabled, otherwise the previous reported input+output.
OpenAI OAuth explicitly rejects preflight mode; no alternate billing route is used.
See [context management](context-management.md) for measured versus unknown
token values, native support, safe boundaries and restart behavior.

Additional opt-in fields retain zero-value behavior for old v1 requests:

- `max_retries` (0..5, default 0): bounded safe retries on the same selected route.
  [Recovery](recovery.md) defines eligibility, partial-output rejection and
  serialized OAuth refresh. No unknown workspace effect is replayed.
- `model_limits` (default false): resolve selected-route metadata once, journal
  the complete `model_info`, use a reported context limit if no explicit window
  was supplied, and validate known output/override limits. Unknown capacities
  require an explicit window. Metadata does not prove account entitlement or
  implementation of every advertised capability. See [models](models.md).
- `max_tasks` (1..16, default 0) enables delegation; `task_turns` (0..256,
  default 0) adds one shared descendant turn reservation pool, and 0 means none. Child grants and declared limits cannot increase;
  descendants inherit the live ancestor deadline. See [delegation](delegation.md).
- `memory_scope` (`user`, `workspace`, `all`, default empty): bounded pinned
  reference projection and scoped read tools. `allow_memory_write` (default
  false) additionally permits attributed CAS updates in work mode, never plan.
  It does not grant workspace writes or exec. See [memory](memory.md).
  With `runtime.memory-bundle.v1` the run also loads the always-on bundle of
  typed boundaries, agreements, intents and preferences, pinned between
  refresh points. See [memory](memory.md#always-on-bundle).
- `memory_types` (optional, `runtime.memory-bundle.v1`): the typed record
  types to load; given, untyped notes do not load. Needs `memory_scope`.
- `identity_default` (optional, `runtime.memory-identity.v1`): 1..1536 bytes
  of English identity reference text, with the record text checks. Only an
  owner-scope client may supply it on a run, queued run or goal template.
  A memory run loads it when the selected user scope has no active
  `identity-self`. `memory_types` must name `identity` when given. The
  `memory_bundle.identity` journal field records ledger revision or default
  SHA-256; a changed default refreshes at `selection_changed`.
- `runtime.memory-self-lessons.v1` adds lesson `subject: "self"` and
  `side: "sustain" | "improve"`, engine-classified source `evidence`, and
  two-unit confirmation in `metadata.self`. The self block follows the
  standing groups, newest first, at most 12 records/3072 bytes; `aged` and
  `self_budget` exclusions remain eligible for related recall and do not
  request consolidation. Owner-created goals inherit both blocks. Agent
  clients and child runs load neither block; an explicit child briefing may
  name an active self lesson for related recall.
- `POST /v1/memory/proposals` accepts optional `identity_baseline`, validated
  whenever present and used only for the first identity add. Identity
  changes need the owner's proposal client and owner spans (`I1`), and may
  change at most two sentences (`I2`). Self fields and sources use `S1`/`S2`.
  Decision items add `self: {side,units,confirmed_in?}` and counts add
  optional `identity` and `self: {sustain,improve}`. See
  [memory](memory.md#identity-and-self-lessons).
- `runtime.goal-aar.v1` adds `aar: true` on goal `reflect`; its slot is
  `request.model_slot`, with the request's explicit route fields empty.
  Active unaccepted goals may reflect once; pause and stop still prevent it.
  Frozen evidence includes original `failure_reason` events, checks, reviews,
  owner input, progress and pinned intent within 128 KiB. AAR has at most
  `min(template.max_tokens, 4096)` output tokens (4096 for an unlimited
  template) and an engine-set 90 seconds, no tools/retries/delegation. Slot
  resolution never waits; a limit skip records memory state `skipped`,
  reason `limit`, and result outcome `skipped`. Only reflection replies may
  carry the four-section `aar`; invalid text is `A1`/`aar_invalid`.
  Without acceptance the engine pins the latest ended top-level goal run's
  final event as the source, ignoring policy source fields.
  `remember` stores `goal.memory.aar` and `goal.memory.counts`, with exactly
  the decision counts shape and omission rules.
  See [durable goals](goal-driver.md#after-action-review).
- `runtime.goal-aar-self-targets.v1` freezes held and active self lessons
  from an owner-created goal's template memory scope into its `aar: true`
  reflection. After policy targets, deduplicated additions are ordered held
  first, then newest revision, scope and name, bounded to 16 entries and
  24 KiB of serialized entries. Revision, entry SHA-256 and existing sources
  are retained for CAS revise/retract and restart/resume. The policy's
  16-target limit and capability are unchanged. Added targets count toward
  the 128 KiB total and are never trimmed; AAR evidence sections shrink first.
  Agent-client goals and non-AAR reflections receive no additions.
  Old frozen operations and goals need no new fields.
- `agent_client`: set by the server, never by the body; true for a registered
  client without owner scope, whose runs load only boundaries and agreements
  at the `user` scope.
- `owner_input` (optional, `runtime.memory-records.v1`): marks the prompt as
  typed on the owner's screen; only the owner-scope client may send it, and
  only top-level runs outside a goal record the mark. See
  [memory](memory.md#commander-input).
- `memory_query` (optional, at most 4,096 bytes) selects bounded lexical
  related recall within that scope, with selection and exclusion receipts.
  Workspace/all scope also enables bounded original conversation search/read
  in that exact workspace. Memory and conversation reads share 12 attempts per
  run; source roles, times, sequence numbers and exact hashes remain observable.
- With `runtime.memory-recall.v1` a memory run's projection loads typed
  decisions, facts, lessons and handoffs by related recall against
  `memory_query`, or else the prompt (12 records, 16 KiB, journaled as
  `memory_projection.related`). A task request (`task_spawn`, `task_team`,
  `POST /v1/runs/{id}/tasks`) may name `memory_records` (up to 12
  `{scope, id}`) the child loads; each must be one the parent may load.
  `POST /v1/memory/gate` returns the decision-point message restating the task
  intent, project intents and boundaries, which the client appends;
  `GET /v1/memory/conversations` is the raw search over ended runs'
  conversations, limited to an agent client's own runs. See
  [memory](memory.md#related-gate-and-raw-search-recall).
- With `runtime.memory-forget.v1`, `POST /v1/memory/forget` (the owner-scope
  client or the operator) retracts a typed record with the forgotten mark,
  restores it, or marks words no record holds yet; extraction never re-adds
  forgotten names or text, and raw search hides it. `notify_run_id` on a
  forget or a memory decision queues one notice on the owner's running run.
  `POST /v1/memory/erasures` returns an erasure scope and a token bound
  to its hash; confirming needs that token and `owner_input` from the
  owner-scope client, and masks the records and their journal text while
  keeping hashes. See
  [memory](memory.md#forgetting-and-full-erasure).
- With `runtime.memory-presumption.v1`, an inferred preference or lesson is
  held, expiring after 60 days, until owner-marked input from a second owner
  session supports it; then it becomes active as presumed. The
  decision item that confirms it carries `presumed` (sessions, confirming
  session and evidence) and the decision counts them in `counts.presumed`. A
  confirmed presumption loads, marked presumed with the owner's words, from the
  session after the confirming one, never for agent clients or subtasks; the
  evidence of one the owner's words retracted is `contradicted_evidence`. See
  [memory](memory.md#presumption).
- With `runtime.memory-compaction.v1`, a memory run journals
  `memory_compaction` (session, reason, turn) when the engine decides to
  compact, never waiting for a client; the first request after the compaction
  carries the rebuilt bundle and, once, the `after_compaction` gate message,
  journaled as `memory_gate`. See [memory](memory.md#after-compaction).
- With `runtime.memory-gate-points.v1`, a goal's policy may set `memory_gate` `{"point": "detour_return" | "scope_check" | "intent_comparison"}` on a run it submits; that run's first model request carries the gate message once, journaled as `memory_gate`. These points remain policy-only. See [memory](memory.md#policy-gate-points).
- `runtime.memory-applicability.v1` provides owner-scoped GET/POST
  `/v1/memory/applicability` for fixed-basis common-memory decisions and original
  receipts. It requires an existing management conversation and adds no client
  registration, extraction or model-tool fields. See
  [common applicability](memory.md#managing-common-applicability).
- `runtime.memory-controls.v1` adds `memory_mode` (`on`, `recall-only`, `off`),
  durable GET/POST `/v1/memory/controls`, metadata-only
  POST `/v1/memory/sources/eligibility`, and typed
  `memory_extraction:{session_id,sources:[{run_id,sequence}]}` on a new tool-less,
  one-turn Plan. Queue/retry admission and every adoption path recheck the
  control and permanent source exclusions. `memory_scope` stays a ceiling.
  It also admits typed `plan_agreement` on ordinary requests and goal templates;
  owner-note restatements use GoalNote revisions with explicit off suppression.
  See [conversation controls](memory.md#conversation-controls) for wire,
  authority, lineage, replay and rollback compatibility.
- With `runtime.memory-detour-return.v1`, a goal run with a memory scope restates each task graph it submitted once, when the graph's end first reaches it (a tool result reporting the end, or the adopted results that complete it), journaled as `memory_gate` point `detour_return` with `graph_progress` `{graph_id, state}`. See [memory](memory.md#side-path-return).
- `auth_binding_id` (assigned by admission when omitted): the public local
  authorization binding. Active work retains a lease; account replacement and
  logout cannot change it. Native continuation, fork and queued work retain the
  original binding unless the request sets `allow_route_change`, while identical request-ID replay retains its original
  receipt. See [authentication control](auth-control.md).
- `source_run_id` and `source_sequence` (both omitted by default): a generic
  reference to an existing durable event in the same workspace. Supply both,
  with a valid run ID and positive uint64 sequence.
  A selected prefix exposes `read_run_event` for exact original events/fields
  inside that prefix, not arbitrary runs. Replies retain the original event
  digest and are limited to 128 KiB; narrower message/command-receipt/review
  fields can avoid unrelated event payload. It shares the 12-attempt reference
  read budget and grants no actions.
  `field: "review_file"` additionally requires `path` and returns one complete
  UTF-8 file from that original review snapshot as text, with its file digest.
  It never reads the current filesystem. Missing, non-UTF-8, incomplete and
  oversized file content fails rather than substituting a newer file.
- `reuse_reads` (default false) requires the selected source prefix. Before
  model input, successful whole-file source reads are checked against the
  current workspace: a text read byte-for-byte, a decoded or document read by
  reading the file again the same way. Reads of chosen pages or with pictures
  are not reused. Up to eight unchanged reads and 32 KiB of file payload
  are projected with their original source references/hashes. Changed,
  unavailable and over-budget candidates are reported, not silently trusted.
  Reused observations can cross another stage only after revalidation again.
- `review_reference` (optional): `{run_id, sequence, target_sha256}` naming a
  complete `review_created` event in the same workspace. The runtime checks
  that exact target. It does not interpret the application's comparison text.
- `goal` is runtime-assigned `{id, operation_id, purpose?}` lineage.
  `purpose: "memory_reflection"` identifies the single tool-free auxiliary
  run; ordinary goal work omits purpose. Public run submission
  rejects this field; the frozen goal dispatcher and its delegated children
  supply it. See [durable goals](goal-driver.md) for admission, controls,
  policy artifacts, aggregate budgets and automatic acceptance provenance.

Run receipts include `id`, `session_id`, `session_index`, `state`, `request`,
timestamps, `sequence` and optional `error`. New runs also record `deadline_at`;
delegated runs add `parent_run_id`, `root_run_id`, `team_id`, `depth` and original
`task_request`. Events have `sequence`, `run_id`,
`kind`, `time` and kind-specific fields such as `run`, `text`, `message`,
`tool_call`, `usage`. Clients preserve complete JSON payloads, including fields
they do not yet render. A terminal non-completed run is not CLI success.

Execution bookkeeping is committed before the terminal `state` event. A
successful answer keeps `completion_audit` immediately before that event;
an unused automatic-skill receipt precedes the audit. Failed and cancelled
runs retain their actual state and error. Finalization of an already terminal
run appends nothing, so it cannot advance the cursor after the execution stream
has closed. Clients still verify that they received the final snapshot's
sequence. Explicit later records, such as review receipts, remain readable, and
replaying an older journal preserves any existing post-terminal records without
rerunning the work.

Optional task `role`, `context` and `instructions` travel together as a bounded
parent-agent brief in the child's new conversation. They do not alter inherited
system policy or grant/model/budget ceilings. The application defines role
semantics; see [delegation](delegation.md).
HTTP failures return `{"error":"..."}` with a non-2xx status.
Team admission failures may also include the durable partial `receipt`; prepared
members are failed without launching them.

### Source references

Before admitting a new run, the core verifies that the source run exists, its
workspace matches and the source sequence exists. Missing runs are not found;
invalid event numbers and cross-workspace references are rejected without
creating or executing a new run. A valid reference may name any durable event;
the core does not parse application plan syntax or require a particular mode.

The two scalar fields are part of the original request, its idempotency
comparison, state events and snapshots, and survive journal reload. Changing
the reference under the same request ID is a conflict. An identical accepted
retransmission returns its original receipt instead of executing again.

This is provenance, not approval, a permission grant, a parent/child link or
automatic model-context injection. Applications decide how to interpret the
referenced data. Delegated children do not inherit a caller-selected source;
their existing parent/root links retain their lineage. No old journal is
rewritten to add a source, and an omitted reference keeps prior behavior.

### Runtime control, delivery and memory events

Instructions carry `request_id` and `text`. `instruction_queued` acknowledges
durable admission; `instruction_applied` records adoption at a complete tool
boundary. It is not proof the provider processed it. Pending accepted input
survives explicit continuation after failure/restart. Settlement and admission
share a lock, preventing an accepted instruction from disappearing at completion.

`instructions_withdrawn` records a session recall on its running run
(`runtime.session-interrupt.v1`): its `withdrawal` holds the recall
`request_id`, whether it stops the run, and the handed-back instructions and
follow-up entries. Those instructions were never applied and are never replayed
as context; a retry with the same `request_id` answers with the recorded result.
`shell_result` (`runtime.user-shell.v1`) is the user message a request's
`shell_results` added before its prompt, with the process record.

#### Owner quit

`runtime.owner-quit.v1`: POST `/v1/workspaces/quit` with
`{"request_id","workspace"}` is the owner leaving the client on purpose. It
needs the `control` grant and the workspace in the client's scope, like an
interrupt. In the workspace it pauses every `active` goal (reason
`owner quit`) so none dispatches again, interrupts every session whose head
run is running (the run and its children stop with the processes they started,
and unapplied instructions and waiting follow-ups come back), then pauses every
follow-up queue that was not paused, without deleting entries (reason
`owner quit`).

`runtime.run-client.v1`: when the caller is a registered client, the quit
covers only that client's work: sessions whose head run it submitted
(`client_id`), the queues of those sessions, and goals it created. Another
agent's sessions, queues and goals in the same folder keep running. The
operator's quit still covers the whole workspace. The body cannot choose the
client; the receipt names it in `client_id`, and a client's request IDs are
its own, so another client reusing one starts a separate quit. Processes the owner started with POST `/v1/shell` and other
workspaces are not touched. A client disconnect does not cut the request
short. A retry with the same `request_id` changes nothing and answers with the
same receipt:

```json
{"request_id":"q1","workspace":"/w",
 "sessions":[{"session_id":"S1","run_id":"R1","stopped":true,"inputs":[{"source":"steer","request_id":"s1","text":"first","time":"..."}]}],
 "paused_queues":["S1"],"paused_goals":["G1"]}
```

Each stopped run records the hand-back as `instructions_withdrawn` with a
`withdrawal.request_id` that starts with `quit-`, so a client that opens again
can tell which runs a quit stopped; paused goals and queues carry the reason
`owner quit`.

#### Owner release of a damaged record

`runtime.recovery-release.v1`: a damaged run or process journal found at
startup holds its workspace, or every workspace when no workspace can be proven
([quarantine](../internal/core/QUARANTINE_API.md)). GET `/v1/workspaces/holds`
(`read` on the workspace) answers `held`, `service_wide`, `released` (records
released in an overlapping workspace) and `holds`: each unreleased record with a
proven workspace as `{kind: run|process, id, code, sequence, workspace,
request_id, session_id, owner_run_id, releasable, blocked_by}`. A record without
a proven workspace shows only as `service_wide`; its identity stays
operator-only. `releasable` says the caller may release the record: the
owner-scope client, allowed on the record's own workspace, whatever depends on it.

`blocked_by` names the live work that depends on a damaged run and the owner
action that ends it while the record holds the workspace, each with `label`,
the first line of its prompt:

- `{kind: goal, id, action: stop, revision}`: POST `/v1/goals/{id}/controls`
  with `expected_control_revision` = `revision`. Stop is the one goal control
  that works under the hold.
- `{kind: queue_item, id, action: abandon, revision, workspace, session_id}`:
  POST `/v1/queues` with that queue key, `expected_revision` = `revision`,
  action `abandon` and `item_id` = `id`.

Goal and queue reads stay refused while held, so a client takes revisions from
the holds, and reads them again after a revision conflict.

POST `/v1/recovery/releases` with `{request_id, workspace, kind, id,
owner_input: {}}`, only from the owner-scope client and naming the record's own
workspace, journals the release and then moves the file byte for byte to
`recovery/preserved/runs/` or `recovery/preserved/processes/` in the data
directory, where no loader reads it. The run, request, session, process and
start identities stay reserved; only that record's hold lifts, and `held` says
whether another record still holds the workspace:

```json
{"release":{"v":1,"request_id":"r1","kind":"run","id":"R7","file":"runs/R7.jsonl",
  "preserved":"recovery/preserved/runs/R7.jsonl","sha256":"...","bytes":4096,
  "workspace":"/w","run_request_id":"q7","session_id":"S1","released_at":"...","owner":"C1"},
 "held":false}
```

A retry with the same `request_id` answers with the same release. Refusals carry
`code`: 404 `not_found`, 403 `recovery_operator_only` (no proven workspace),
409 `recovery_blocked` with `blocked_by`, 409 `already_released` with the
original `release`, 409 `recovery_changed` (the file changed or vanished) and
409 `request_conflict`. A session that holds a released run cannot be rebuilt:
a submit or continuation into it gets 409 `session_damaged` naming the run, and
new work starts a new conversation. Forks, sources and reviews naming the run
keep 503 `journal_quarantined`.

The registry `recovery/releases.jsonl` is append-only and synced before the
move. At startup a missing preserved copy is reported as `preserved_missing`,
the original back in place as `reappeared` (never loaded), and a move a crash
cut short is finished; none of these stops the engine, and only registry damage
beyond a torn last line does. After a release, a queue whose session holds the
run loads with a problem and admits nothing, a graph with the run as a node is
not loaded, and goal recovery leaves an operation on the run as recorded.
GET `/v1/recovery` adds `released` (each release with `preserved_missing` and
`reappeared`), and the diagnostics `runtime.configuration` check adds
`observed.recovery {held, released, service_wide}`.

Persistent processes are core-owned pipe sessions, not PTYs or a daemon-crash
reattachment mechanism. Observer disconnect leaves them alive within their
explicit deadline, and so does natural originating-run completion, except as
`runtime.process-lifetime.v1` below. Cancellation, failure and shutdown stop
owned process groups, kept or not.

`runtime.process-lifetime.v1`: `process_start` and POST
`/v1/runs/{id}/processes` take optional `keep` (boolean), recorded in the
process record's `request` and part of its retransmission identity. The run
request field `end_processes_with_run` (boolean) is for one-shot clients. When
a run ends normally and its request sets that field, a goal owns the run, or
the run is a delegated task or graph child, the processes it started without
`keep` are stopped and its later starts without `keep` are refused, including
one that raced the end. Other runs leave their processes running after a
normal end. A delegated child has its own session, so its parent cannot reach
its processes; a continued child shares the earlier child's session. Pipe
processes and `run_command` get `PYTHONUNBUFFERED=1` unless the environment
already sets it. Process events use separate
cursors and distinguish queued stdin from written input. Restart marks active
records interrupted without respawning commands. See [runtime control](runtime-control.md).

Child journals are the terminal-result delivery source. `task_spawned`,
`team_created` and prepared-member state records describe admission; `task_result` durably
adopts the exact child ID/terminal sequence and full receipt plus bounded text.
Queries do not consume delivery. Explicit continuation can adopt undelivered
results after restart without rerunning a child. Parent success does not imply
all children succeeded. Agent input carries `task_message` provenance and never
becomes user approval. Full native child data stays available in its run events.

`memory_bundle` records the always-on bundle a run loaded: its refresh point
(or the earlier bundle event it reuses), record keys, revisions and types,
each budget's use, overflow, `consolidation_needed` and exclusions, never
record text. A run journals it again after a compaction.

`memory_projection` records selected entries, global ledger revision,
SHA-256 of those entries, exclusions and optional related-selection metadata.
Projection remains fixed for a run; explicit memory
tools may read newer revisions. Retraction excludes future default projections,
not past journals. Operator/agent provenance describes the writing path, never
future permission. All entry changes are revision checked and preserved in the
separate private memory ledger.

`read_reuse` records the bounded revalidated file inputs. It is a snapshot,
not a guarantee against later writes. `browser_capability` records an explicitly
configured executable (or configuration error), without profiles or login data.
The selected executable is provided to authorized `run_command` children as
`BIV_CORE_CHROMIUM`; an inherited variable with that name cannot override it.
Configuration is data, not a new process-execution grant.

An explicit browser selection may include mode `local`. This exposes
`observe_html {path,width,height}` and shares `max_reads` with browser research.
The tool reads a UTF-8 workspace file through the normal bounded file reader
and renders those exact bytes in a new headless Chromium profile. It never
opens a file URL, attaches to an owner profile or grants workspace writes or
command execution. Page scripts and external requests are disabled.
The existing `browser_read` event uses `operation: "observe"`, `path`,
`input_sha256` and a result with `mode: "local"`. Its optional `layout` records
viewport/document dimensions, horizontal overflow and up to 256 text rectangles.
Text is bounded, blocked resources are counted, and incomplete observations
stay incomplete. This static main-document observation does not certify visual
quality, JavaScript behavior or interaction. Required command receipts are
still required.

With `runtime.browser-snapshot.v1`/`runtime.browser-screenshot.v1`, mode `fresh` or `local` also offers a run page (`browser_open/snapshot/find/text/screenshot/wait`): refs trusted only on their snapshot, `browser_action` records, screenshots as workspace-scoped images in a tool result message's `result_images` (newest three attached per model call); see [research.md](research.md).

With `runtime.browser-local-qa.v1`, mode `dev` in a Work run with `allow_exec` opens the run's own dev server (`http://127.0.0.1|localhost:PORT`, the port's listeners all in the process group of a process the run, its task tree or its goal started, checked with lsof; requests reach that origin only) and offers `browser_act/console/baseline/layout/contrast/motion`, journaled as `browser_action` records; Plan and read-only runs get an error; see [research.md](research.md).

### Streamed progress

With `runtime.stream-progress.v1`, a run journals the live progress a client can show besides
answer text (`text_delta`):

- `thinking_delta`, field `text`: the model's thinking (Anthropic thinking;
  on the ChatGPT subscription route, reasoning summaries requested with
  `summary: "auto"`, parts joined by a blank line), coalesced about every
  100 ms. A thinking run ends at the call's next `text_delta`,
  `tool_call_preview` or `model_metrics`.
- `tool_call_preview`, field `tool_preview` {`call_id`, `name`, `arguments`,
  `bytes`, `truncated`, `complete`}: a tool call while the model writes it.
  `arguments` is the object parsed from the JSON so far (an open string is
  closed; an unfinished key, number or literal is dropped); a string over
  4 KiB keeps its last 4 KiB and sets `truncated`. One preview starts the call,
  others follow at most every 250 ms, and the last has `complete: true`. The
  call itself follows as `tool_started` with the same id.
- `command_output`, field `command_output` {`tool_call_id`, `tail`, `bytes`}:
  a running `run_command`'s last 4 KiB of output (UTF-8, ANSI kept) and total
  bytes, at most every 250 ms, always before that call's tool result (a
  `message` with role `tool` and the same `tool_call_id`). Only a run with an
  evidence scope also journals `command_started` and `command_finished`.

These are views; `message`, `tool_started`, the tool result and
`command_finished` stay authoritative. A new `model_request` starts a new
attempt, so previews of an attempt that did not finish are void. The Claude
Code route streams the same events from Claude Code's partial messages.

### Completion audit

`runtime.work-disposition.v1` additionally accepts ordinary
`work_disposition:{"version":1}` requests and keeps an optional
`audit.work_disposition` result. It binds the model's own result description to
the exact final assistant event and the following completed state; it is not
task acceptance or permission. `GET /v1/work/pending` observes remaining items,
and a new explicit ordinary request can name their exact resume reference.
The existing submission response remains 202. See [work results](work-disposition.md)
for fields, finality, source authority, conservative resolution and compatibility.

With `runtime.completion-audit.v1`, a run that completes with a final
answer journals one `completion_audit` event just before its `completed` state, field
`audit` {`findings`, `problems`}. Each finding is {`kind`, `claim`, `file`,
`line`, `text`, `reason`}:

- `unbacked_claim`: the answer says checks pass (English or Korean, such as
  "all tests pass", "build succeeds", "all checks pass", or the same claims in
  Korean) and no `run_command` or process of the run that exited 0
  shows that kind. `claim` is `test`, `build`, `lint`, `typecheck` or `check`
  (any kind). `text` is the sentence.
- `placeholder`, `skipped_test`: a line the run added to a file it wrote holds
  TODO, FIXME, XXX, "not implemented", `NotImplementedError`, or a skipped or
  focused test (`t.Skip`, `@pytest.mark.skip`/`xfail`, `it.skip`, `xit`,
  `.only(`, `test.todo`). Added means absent from the evidence baseline, or,
  without one, absent from the file just before each `write_file` and from
  the text each `edit_file` replaced.

`problems` lists what the audit could not read. The audit is information and
never changes how the run ends. A goal `accept` or `finish` is refused while
the accepted run's tree has findings; see
[durable goals](goal-driver.md#application-decisions).

### Usage and model observations

The flat `usage` fields retain their v1 meaning: OpenAI `input_tokens` is total
input, whereas Anthropic `input_tokens` is ordinary input. They must not be
aggregated as if those meanings matched. `known` means at least one old counter
was reported, not that every counter is known.

New adapter results add `usage.normalized`:

- `total_input_tokens`: ordinary + cache-read + cache-write.
- `ordinary_input_tokens`: input that is neither a cache read nor a cache write.
- `cache_read_tokens`, `cache_write_tokens`, `output_tokens`.

Every normalized counter is an integer or `null`. Zero is measured zero;
missing/null provider fields are unknown. Derived values are present only when
all required components are known. In particular, OpenAI responses without a
write counter do not imply zero writes or a known ordinary-input count.
Anthropic streaming counters replace previous values cumulatively; omitted/null
deltas preserve earlier values. Negative, inconsistent or overflowing counts
fail the provider turn. Older journals have no `normalized` object and are not
rewritten or reinterpreted.

The existing `model_request` event gains a `model_request` object containing
the 1-based `turn`, effective `cache`, `system_sha256`, `tools_sha256`,
`system_bytes`, `tools_json_bytes`, `messages_json_bytes` and `message_count`.
These describe the canonical core input, not the provider's rendered wire
request, tokenizer or cache identity. They contain no credential values.
Additional diagnostics include `messages_sha256`, the digest of the core's
affinity hint as `cache_key_sha256` when reuse is selected, and the prior
request's `previous_messages_sha256`. Within one run,
`previous_prefix_retained` and `common_message_prefix_bytes` compare canonical
message JSON with the preceding request, excluding its closing array bracket.
The first request has no comparison; compaction can break that prefix.
`web_search: true` marks a request that offered the route's hosted web search
(`runtime.hosted-search.v1`); the hosted tool is not part of `tools_sha256`.
The optional `common_memory_sha256` is the exact common-reference set admitted
for that generation call. An explicit canonical empty digest differs from a
missing legacy observation (unknown). Counting and compaction do not overwrite
this generation provenance. A portable reconstruction caused by changing common
references uses `context_provider_state_dropped` with checkpoint reason
`memory_applicability_changed`, preserving original messages and tool results,
ending an existing provider process before replacement and rechecking budgets.
See [common references](memory.md#receiving-confirmed-common-references).

These fields explain core-input changes but do not prove provider wire equality,
cache availability or an actual hit. Provider-reported usage remains the source
for cache token counts.
Requests and metrics add 1-based `attempt` for generation retries. A
`model_recovery` event records the classified category and recovery decision
(`retry`, `refresh`, `compact`, `drop_provider_state` or `stop`). The overflow
summary after native compaction still exceeded the budget is recorded the same
way, without an HTTP status: category and `failure_reason` `context_overflow`,
`failure_action` `compact`, action `compact` while the run continues or `stop`
with `outcome: exhausted` when that one pass did not fit.

`runtime.failure-reasons.v1` adds to `model_recovery`, all optional:
`failure_reason` (one of `rate_limit_short`, `plan_window_used`, `spend_cap`,
`overloaded`, `rate_limit_unknown`, `auth_expired`, `auth_revoked`,
`model_entitlement`, `context_overflow`, `provider_state_rejected`,
`image_rejected`, `policy_refusal`, `bad_request`, `stream_cut`,
`stream_stall`, `server_error`, `route_process_failed`, `unknown`),
`failure_action` (one of `retry`, `wait_retry`, `wait_reset`, `refresh`,
`compact`, `drop_state`, `switch_route`, `stop_owner`), `outcome` (`stopped`,
`exhausted`; empty while the engine continues), `route` (`provider`, `auth`,
`model`, `account` as the auth binding digest, `slot`), `phase`
(`before_first_byte`, `mid_stream`, `tool_wait`, `process_start`),
`provider_code` (a documented code as sent; any other as
`sha256:<12 hex>:<length>`), `retry_after_ms`, `reset_at`, `quota_used_pct`,
`provider_request_id`, `elapsed_ms`, `bytes_before_fail` and `diagnostic_ref`.
A successful `model_metrics` that follows open failures carries `recovered:
{failure_reason, failure_action, outcome: "recovered", failures}`. A
cancellation or run deadline has no `failure_reason`. The table, the actions'
meaning and why `wait_reset` and `switch_route` appear only at admission are in
[recovery](recovery.md#failure-reasons-runtimefailure-reasonsv1).

`runtime.diagnostic-bodies.v1`: for `rate_limit_unknown`, `bad_request`,
`unknown` and `route_process_failed`, `diagnostic_ref` names a masked body of
at most 4 KiB kept 30 days under the data directory; only
`GET /v1/diagnostics/bodies/{id}` with operator authority returns it
(`id`, `created_at`, `run_id`, `turn`, `attempt`, `failure_reason`,
`http_status`, `provider_code`, `provider`, `auth`, `model`, `body`,
`body_bytes`, `truncated`, `redactions`, `echoes_dropped`); an expired or
unknown id is 404. Masking rules are in [recovery](recovery.md).

`runtime.failure-summary.v1`: `GET /v1/diagnostics/failures/summary` with
`day=YYYY-MM-DD` (the engine's local day; omitted means today) returns `day`,
`from`, `to`, `failures`, `unknown`, `unknown_ratio`, `by_reason_route`
(`failure_reason`, route fields, `count`), `by_action` (`failure_action`,
`total`, `recovered`, `exhausted`, `stopped`, `unresolved`, `recovered_rate`,
`exhausted_rate`), `waited_ms` (the retry delays the engine waited),
`failed_runs` (`failure_reason`, `category`, `count` of runs that ended
failed that day), `bursts` (three or more failures with one reason within ten
minutes: `failure_reason`, `count`, `from`, `to`), `new_provider_codes`
(codes no earlier record carried) and `plan_lines` (each failure's
`quota_used_pct` against its slot's `switch_at_percent`/`stop_at_percent`, 20
and 3 without a slot, with `line` `above`, `switch`, `stop` or `unknown`). It
needs the `read` grant with owner scope (a `/` registration) or operator
authority, because it spans every workspace. It contains no bodies or text.
Reported failed-attempt usage has `purpose: "failed_attempt"` and must not be
treated as successful current context; missing usage remains unknown.

A new `model_metrics` event contains the matching `turn`, `duration_ms`,
nullable `first_text_ms`, and `succeeded`. Time starts immediately before
`Backend.Complete` and ends when it returns, including transport/stream work and
durable text callbacks but excluding credential resolution and tool execution.
First text is not first token: hidden reasoning and tool deltas do not trigger
it. No-text calls have `null`, including tool-only calls. Metrics are emitted
on backend failure too, when the journal is writable; a failed call is not
fabricated zero usage. `succeeded` describes this model call, not the whole run.

Clients must tolerate additive event kinds and fields.
Compaction calls use the same metric/usage kinds with `purpose: "compaction"`.
Their usage is separate from generation and does not represent current context
size. Context decisions, prefix snapshots and committed replacements use the
additive `context_check`, `context_prefix`, `context_compacted`,
`context_route_changed`, `context_provider_state_dropped`, `tool_results_folded`
([tool results](context-management.md#tool-results)) and `model_window`
([the model's window](context-management.md#the-models-window)) event kinds.
Preflight `context_check.context` adds `stage` (`before`/`after_compaction`),
`window_tokens`, `output_reserve_tokens`, optional nonzero `margin_tokens`,
`input_budget_tokens`, optional `count_duration_ms`, and `token_count` on success.
The latter has nonnegative `input_tokens`, a `kind` (`provider_count` or
`provider_estimate`) and an endpoint `source`. No `token_count` means unavailable
or not performed, never zero. Counting is not generation usage.

Authentication and daemon administration are implemented and authorized by
Biv Core. Its CLI is an administration client; Biv can own the visible
interaction through documented runtime operations without implementing the
credential workflow or forwarding administration commands. The additional
`/v1/auth` and `/v1/shutdown` routes remain runtime administration. The approved
client-capability extension enforces exact workspace and operation scopes.
`runtime.clients.owner-scope.v1` adds operator-registered owner scope
(`workspaces: ["/"]`, every canonical workspace) and the delegable
`billing.api-key` grant for explicitly requested API-key runs; API-key goal
assignment stays operator-only. See [client sessions](shared-runtime.md#client-sessions).

`runtime.run-client.v1`: a run request, a goal template and a queued
follow-up carry `client_id`, the registered client that submitted them. The
server sets it from the caller's credential; the operator leaves it empty. A
body may repeat the caller's own ID; any other value is refused as invalid
(HTTP 400). Work the engine starts by itself keeps the submitter's ID: runs a
goal launches, task, team and graph children, and runs started from a queued
follow-up. An identical retry by the same client still answers with its first
receipt; the same request ID from another client conflicts. A request recorded
without a client (the operator's, or one admitted before this feature) still
answers any caller's identical retry.

`runtime.client-limits.v1`: a registration may set `max_active_runs`
(0 to 64) and `stop_at_left_percent` (0 to 99); 0 means no limit. Both apply
to that client's POST `/v1/runs`, POST `/v1/goals` and POST `/v1/queues`
changes that carry a request, never to the operator. `max_active_runs` counts
the client's running root runs; at the limit the request is refused with HTTP
429 and code `client_run_limit`. `stop_at_left_percent` reads the plan
windows the engine last recorded for a subscription route (`GET /v1/quota`):
if a window that limits the route's model (see [Model slots](model-catalog.md#model-slots))
has less left than the floor, the request is refused with HTTP 429,
code `client_quota_floor` and a message naming the window and its reset time.
A model slot is refused only when every route it may use is under the floor.
Unknown status admits, and API-key routes are not limited by the floor.
Retries of an admitted request are not refused. Runs an admitted goal launches
later, and runs started from an admitted follow-up, are not checked again. With
`max_active_runs` reached, a follow-up for a running session is refused too.

```json
{"error":"client run limit: 2 of 2 runs are running","code":"client_run_limit"}
```
`runtime.auth.v1` adds [core-owned login transactions and revision-bound
authentication control](auth-control.md). Caller names are not authorization.
Existing provider credential storage and identifiers are unchanged. Local
compatibility fixtures do not certify official independent-client OAuth support
or live account acceptance.

`runtime.auth-login-browser.v1`: a login start may carry `"open_browser": true`.
The core then opens the authorization URL in the desktop's default browser
(macOS `open`), only for the call that created the login and only for an
`https` URL, and answers with `"browser": "opened"` or `"failed"`. A failed open
leaves the login awaiting authorization with its URL. The flag is not stored,
and a replayed start never opens the page again.

## Existing data

Version-1 credential bytes and their record identifiers are bound to the absolute
path of their vault directory, so a data directory cannot be moved or renamed.
Another directory is used only when it is named with `--data-dir`, with clients
pointed at that directory's socket. There is no silent migration or fallback
between directories.
