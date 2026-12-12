# TUI integration: implemented client contract

This is the implemented client boundary used by the TUI. Interaction rules are
in [the TUI specification](tui.md).

## Where code lives

- `internal/screen`: the screen. `docs/tui.md` describes it.
- `cmd/biv`, `internal/cli`, `internal/client`, `internal/protocol`: the
  CLI, this client contract and the runtime controls.
- Generic execution changes belong in Biv Core, not here.

## Real operations available now

The TUI lives in the Biv module and can use `internal/client` directly.
It must not start another CLI process to drive these operations.
HTTP methods block until their response; `Events` blocks for the observation
lifetime. Keep these off the UI event loop and give the observer its own
cancellable context. A callback must acknowledge an applied state transition,
not merely an unprocessed message placed into a UI queue.

| Operation | Go client method | Returned meaning |
| --- | --- | --- |
| Submit Plan/Work intent | `Submit(ctx, protocol.Request)` | `protocol.Run`: durable run receipt, possibly an existing run for an identical request ID. `Request.AllowRouteChange` (engine feature `runtime.session-route-change.v1`) asks the engine to continue the named session or fork on another provider, auth mode, model or signed-in account; the caller sets it and `Submit` only forwards it, and `protocol.DecodeRouteChange` reads the run's `context_route_changed` record. When the named session belongs to a previously signed-in account (HTTP 409 `binding_mismatch`), the request is resubmitted once as a new session; the old session is unchanged |
| Read sign-in state | `AuthStatus(ctx)` | `[]protocol.AuthEntry`, one per provider and mode. With `runtime.claude-code-route.v1` the `anthropic`/`oauth` entry reports Claude Code's own login and carries `SignInCommand`, the one command the user runs to sign in. |
| Start a subscription sign-in | `StartLogin(ctx, protocol.LoginStart)` | `protocol.LoginInfo` with the authorization URL. With `runtime.auth-login-browser.v1` the engine opens the page itself and `Browser` is `opened` or `failed`; the URL stays as the fallback With `runtime.claude-code-route.v1` a sign-in for `anthropic` is refused with 409 `own_login_route` (`HTTPError.Code`); show `SignInCommand` instead. |
| Read the engine's advertised features | `Features(ctx)` | Feature names from `/v1/capabilities` of a Biv Core v1 engine; a core that refuses the endpoint returns its refusal as the error |
| Read plan-limit status | `QuotaStatuses(ctx)`, `QueryQuota(ctx, provider)` | What subscription accounts last reported about their plan windows (`runtime.quota-status.v1`): used share, window length, reset time, observation time and source. `QueryQuota` makes the engine ask the provider unless its record is under 30 seconds old. With `runtime.claude-code-route.v1`, `QueryQuota(ctx, "anthropic")` reads Claude Code's own `/usage` (no model call); windows `five_hour`, `seven_day`, `seven_day_<family>` |
| Read route and provider-state records | `protocol.DecodeRouteChange(event)`, `protocol.DecodeProviderStateDrop(event)` | A run's `context_route_changed` record (`dropped_provider_state`, and with `runtime.session-route-restore.v1` `restored_provider_state`: messages whose state, written earlier by the route now in use, is back) and its `context_provider_state_dropped` record (`runtime.provider-state-retry.v1`: the provider refused that state, the engine left it out and resent the turn once) |
| Inspect one run | `Snapshot(ctx, id)` | Current run snapshot, not an event replay |
| Inspect runs | `List(ctx)` | Full run receipts; UI may filter/group locally |
| Read/rename session labels | `SessionLabels`, `ChangeSessionLabel` | Workspace-scoped metadata and exact revision-bound original events |
| Inspect an explicit model route | `Model(ctx, protocol.ModelQuery)` | Lossless `ModelInfo`, not an available-model catalogue or a route change |
| Read the pinned default route | `ModelDefault(ctx)` | `*protocol.ModelDefault` (provider, auth, model, effort) kept by Biv Core; nil when nothing is pinned |
| Pin or clear the default route | `SetModelDefault(ctx, protocol.ModelDefault)`, `ClearModelDefault(ctx)` | Subscription routes only: an API-key route fails with `protocol.ErrSubscriptionRoute` before any call. The core requires the `control` grant and an owner-scope registration |
| Replay/follow | `Events(ctx, id, after, consume)` | Last successfully consumed cursor and an error, including on disconnect |
| Additional instruction | `Steer(ctx, id, protocol.Instruction)` | `InstructionReceipt`: durable queue admission |
| Follow-up work | `Queue`, `ChangeQueue`, `QueueEvents` | Separate durable next-run custody, revision-checked edits and original cursors |
| Request cancellation | `Cancel(ctx, id)` | Request accepted; wait for an observed terminal state |
| Create a bounded review | `Review(ctx, id, protocol.ReviewRequest)` | Complete `review_created` event, including diff and explicitly selected command checks |
| Record explicit acceptance | `Accept(ctx, id, protocol.AcceptanceRequest)` | Complete `acceptance_recorded` event for the unchanged reviewed target |
| Read/save a scoped draft | `Draft(ctx, DraftKey)`, `SaveDraft(ctx, DraftChange)` | Exact current text or a revision-bound save receipt |
| Act on the user's memory request | `ApplyMemoryRequests(ctx, workspace, runID)` | `protocol.MemoryRequestResult`: `Retracted`, `Restored`, `Skipped` reasons and pending `Erasures`; `Line()` for the faint end line. Nothing for a turn without `owner_input` |
| Forget or restore one record | `ForgetMemory(ctx, protocol.MemoryKey, restore)` | `protocol.MemoryForgetResult` with the new revision |
| Show and confirm a full erasure | `EraseScope(ctx, workspace, records)`, `ConfirmErase(ctx, workspace, scope, protocol.OwnerInput)` | `protocol.MemoryErasureScope` to show and ask once; `protocol.MemoryErasureReceipt`. A 409 is `ErrErasureChanged`: show a fresh scope and ask again |
| Explicit images | `UploadImage`, `Image` | Immutable image references and original stored bytes. `Image(ctx, workspace, id)` also fetches a browser screenshot, baseline diff or motion sheet by the ID in its `browser_action` record (`BrowserAction.Images()`) |
| Discover/start an editor | `Editors(ctx, DraftKey)`, `StartEditor(ctx, EditorRequest)` | Pending scope-bound candidates or a core-owned PTY editor |
| Inspect/import/discard a candidate | `Editor(ctx, id)`, `FinishEditor(ctx, id, key, EditorFinish)`, `DiscardEditor(ctx, id)` | Current candidate, hash/CAS-bound draft receipt, or explicit discard |
| Observe and connect process I/O | `Process`, `Processes`, `ProcessEvents`, `WriteProcess`, `ResizeProcess`, `CancelProcess` | Core-owned process records, exact bytes and explicit control receipts |
| Stop sessions' processes on an explicit exit | `StopSessionProcesses(ctx, sessionIDs)` | `SessionProcesses`: `Stopped` (running, not kept, cancellation accepted), `Kept` (`request.keep`, still running) and `Failed` (process and error). Uses only `GET /v1/processes` and `POST /v1/processes/{id}/cancel`; tries every process and joins the per-process errors. Finished and other-session processes are left alone |
| Discover/inspect skills | `Skills(ctx, workspace, scope)`, `Skill(ctx, workspace, scope, id)` | Lossless descriptors and exact content; `Skill.Ref()` pins scope/ID/SHA-256 |
| Inspect language servers | `LSPServers(ctx)`, `LSPServer(ctx, id)` | Explicit core-owned server records, never automatic startup |
| Query code intelligence | `QueryLSP(ctx, id, LSPQueryRequest)` | Full native `LSPQueryReply`; inspect its `Error` and `Result.Current` |
| Review/decide LSP text edits | `ReviewLSPEdit`, `DecideLSPEdit` | Stored selected diffs, exact action decisions, file outcomes and synchronization errors |
| Inspect/decide one pending effect | `PendingApprovals(ctx, id)`, `DecideApproval(ctx, id, ApprovalDecision)` | Original requested/decided events, exact action digest; no grant or outcome change |
| Structured questions | `Questions`, `AnswerQuestion` | Exact question/answer events; free text and required-decision handling, no action grants |
| Private PTY value | `SecretPrompt`, `SendSecret`, `SecretReceipt` | Fresh prompt binding and value-free delivery receipts; no value resend |
| Compare observed run prefixes | `Compare(ctx, leftID, rightID)` | Each snapshot's sequence, latest assistant message/review and original usage records; never follows future events |
| Submit/observe/cancel a graph | `SubmitGraph`, `Graphs`, `Graph`, `CancelGraph` | Original admission or current graph/node outcomes; no client scheduling |
| Aggregate retained usage | `Usage(ctx, workspace)` | Route/purpose groups, reported partial sums, missing samples and source cursors |
| Observe the core machine | `Resources(ctx, workspace)` | Timestamped host/runtime/disk measurements and per-source errors |
| Read a completed Plan proposal | `Plan(ctx, id)` | Complete run/source event plus validated ordered steps; no approval or step-progress state. `protocol.ErrNoPlan` when the final reply has no plan block, plain `protocol.ErrPlan` when the block or the source is invalid |
| Read and decide the project proposal inbox | `ProposalInbox(ctx, workspace)`, `ChangeProposalState(ctx, protocol.ProposalStateChange)` | Grouped entries with stable keys, counts, sources and states, and the state change receipt. `protocol.NewProposalStateChange` derives an idempotent request ID; `From` is compare-and-set (HTTP 409 when it no longer holds) |
| End of a single run | `InboxAfterRun(ctx, runID)`, `ReportProposals(ctx, workspace, entries)` | Records the run's proposals block, then returns the workspace's `recorded` entries; `ReportProposals` moves the ones shown to `in_report` and skips any changed meanwhile. `protocol.InboxLine(entries)` is the short line |
| End of a goal | `GoalResult(ctx, id)` | For an ended goal also records its runs' proposals, moves the inbox's `recorded` entries to `in_report` and names them in `Inbox` (`Line`, `Entries`); an inbox failure only sets `Inbox.Error` |
| Submit Work referencing a plan | `SubmitFromPlan(ctx, request, sourceID)` | Validated same-workspace proposal carried as a persisted source run/message reference that Biv Core renders for the model (`source_context`); the task prompt is left as written; explicit grants remain unchanged |

Waiting follow-up entries support editing, withdrawal and reordering; the core
owns progress after success and pauses after failure/cancellation. Required
questions and approvals hold advancement. See [queue](https://github.com/bivlabs/biv/blob/main/core/docs/follow-up-queue.md).
Fork submission uses the optional
`Request.Fork` reference rather than a second runtime or a filesystem clone.
Core history, HTTP, CLI and actual fork/compare TUI checks passed.
See Biv Core's [forks](https://github.com/bivlabs/biv/blob/main/core/docs/forks.md).
Authentication, core lifecycle and process administration stay in Biv Core.
Interactive terminal connection is presentation only: `internal/terminal`
implements the `tea.Exec` interface shape without starting an OS process.
It preserves unresolved input/resize requests and detaches on output loss.
Draft/editor ownership, bounds and exact fields are in the
[core contract](https://github.com/bivlabs/biv/blob/main/core/docs/drafts-editor.md).
The structured proposal and its failure boundaries are specified in
[Plan plans](plan-block.md).
The exact requested field map and recorded JSON payloads are in
[first-screen field availability](design-payloads.md).

Request options and bounds are defined in
[runtime controls](runtime-controls.md). The client rejects invalid combinations
before network access; the core remains the enforcement owner. Defaults are not
silently changed by the UI. Separate opt-in decisions are needed for delegation,
memory, memory writes, workspace writes and command execution.
`Request.Skills` and `Request.LSPServers` are additional explicit selections,
each capped at eight unique entries. They do not grant execution or writes.
Inspect skill content before pinning its hash, and never silently replace that
hash after a catalog refresh. Select only running same-workspace language
servers. Core restarts invalidate their ephemeral IDs; Biv must not start
replacement servers. The complete [code intelligence contract](https://github.com/bivlabs/biv/blob/main/core/docs/code-intelligence.md)
defines native result preservation and the limited meaning of `Current`.
Advanced queries return proposals; only the separate
[selected edit API](https://github.com/bivlabs/biv/blob/main/core/docs/lsp-edits.md) applies one stored diff
with the original run's write grant and a fresh document check.

`Request.ApprovalPolicy` is empty/`granted` for existing whole-run grants or
`ask` for per-action decisions. It never arms a grant. Pending records retain
their complete requested event; `protocol.DecodeApproval` validates the exact
workspace/tool JSON hash. `DecodeApprovalDecision` validates a decision event.
The [decision contract](https://github.com/bivlabs/biv/blob/main/core/docs/action-approvals.md) specifies
unknown acknowledgement recovery and expired requests.

`Compare` pins each side before reading its history and stops exactly at that
sequence, even for running/failed runs. It rejects gaps and different
workspaces, retains original JSON/native data, and closes its observer without
cancelling execution. `ComparisonSide.Message` is the latest observed assistant
message, not necessarily a final answer. Usage entries are source records, not
an invented aggregate or a cost estimate.

`GraphRequest` validates the full bounded dependency graph before submission.
Node IDs, run IDs and opaque internal task request IDs are distinct. Graph
`waiting` must not be shown as executing just because its reserved run is live.
`DecodeGraph` and `DecodeGraphProgress` project original parent events; the
complete raw events remain available. With `runtime.goal-write-scopes.v1` a
task may carry `write_scope`, 1 to 32 workspace-relative paths, only with
`allow_write` and never with `allow_delegate`; Biv calls it the task's Scope.
`DecodeCheckTree` reads a goal check run's `check_tree` event: the `Before` and
`After` fingerprints and the `Verdict` (`unchanged` or `undecidable`). Uncertain submissions retain the exact
request ID/body, including in the exit handoff. A task carries `role`,
`context`, `instructions`, `model_slot` and `batch`; a node held at a goal's
plan-limit gate is `waiting` with `reason` and `PlanWait`, its deadline paused,
which a screen shows as held, not executing. `GraphProgress` carries the same
`PlanWait`. A graph view marshals back to Biv Core's exact JSON, unknown
fields included. See the [graph contract](https://github.com/bivlabs/biv/blob/main/core/docs/graphs.md).

`Usage` sums only normalized reported samples, distinguishes missing from zero
and groups generation/failed attempts/compaction. `Resources` observes the core
machine, not the client. Both retain original JSON. See [observations](https://github.com/bivlabs/biv/blob/main/core/docs/observations.md).
Remote connections use a Biv Core-owned [SSH socket connection](https://github.com/bivlabs/biv/blob/main/core/docs/remote.md).
TUI `--workspace` is an explicit core-side absolute path; Biv starts no SSH
process, performs no path translation and borrows no local Git state.

### Model inspection

`ModelQuery` contains `Provider`, `Auth` and `Model`. The selected route is
required; `Model` sends a GET to `/v1/models` with encoded query values.
Returned provider, auth and requested model must match. A different canonical
`model` is retained for display, never substituted into a submission.

`ModelInfo` exposes the reported nullable context/output limits, effective input
percentage, counting kind, source and lifecycle. Unknown capacities remain
unknown. Capabilities, native data and unknown fields stay intact in its original
JSON response, including large integers. Inspection failures do not authorize a
fallback, and metadata does not prove account entitlement or turn on preflight.

### Workspace evidence and review

`Request.Evidence` is an optional `*protocol.EvidenceScope` with literal
`Paths` and `Exclude` lists. No scope is inferred. It changes observation, not
permissions. `EvidenceScope.Validate` checks path/count bounds before transport.
The runtime's [evidence contract](https://github.com/bivlabs/biv/blob/main/core/docs/review.md) defines hashes,
limits, binary content, diff and incomplete observations.

`ReviewRequest` has `RequestID` and `Checks []CheckRef`; each reference has
`RunID` and `Sequence` and must refer to this run's actual command result.
`AcceptanceRequest` has `RequestID` and `ReviewSequence`. Methods validate
returned run/kind/request identities and referenced selections while retaining
the entire original event. They do not create a model run or execute a command.

Both operations use explicit idempotency IDs. After an uncertain response,
retry the same body and ID. Review does not imply acceptance; neither changes
the run outcome or execution end time. Acceptance rechecks the observed target
and fails on a changed/incomplete workspace. It records a local API action with
unverified human identity, not an authenticated-human or tests-passed claim.

The terminal stream may already be closed: replay from the last consumed cursor
after these POST receipts and on reopening. Never jump to a returned sequence
and lose intervening records. A target and its acceptance are historical facts;
later edits are not covered.

### Shared application policy

`internal/protocol` exposes the existing Biv submission policy to both clients:

- `ApplicationInstructions(mode)` returns the Plan or Work instructions.
  Work stays in English (thinking, messages while working, tool arguments);
  project files and commit messages follow the project's own language; only
  questions to the user and the final reply use the language of the user's
  request.
- `DefaultMaxTurns`, `DefaultMaxTokens`, `DefaultTimeoutSeconds` and
  `DefaultMaxRetries` are 0, 0, 0 and 5. `max_turns` 0 asks Biv Core
  (`runtime.run-limit-defaults.v1`) for no model/tool round limit and
  `timeout_seconds` 0 for its default deadline of 21,600 s (six hours), so a
  long task is not cut off by a client limit; explicit values are at most
  `MaxRunTurns` and `MaxRunTimeoutSeconds`, and retries at most `MaxRunRetries`.
  Populate these explicitly;
  `Request.Validate` does not apply defaults. With `max_retries` above 0
  Biv Core retries a transient provider failure on the same route before any
  output; Biv never resubmits by itself.
  `max_tokens` 0 asks Biv Core (`runtime.model-output-limit.v1`) to use the
  selected model's reported output maximum; explicit values are 1..1048576
  (`MaxOutputTokens`). An enabled thinking budget is compared with the resolved
  value by Biv Core, not locally.
- `PlanReferenceHeader` is the exact separator before the plan JSON that
  earlier releases of `SubmitFromPlan` appended to the prompt. A view may remove
  only a verified final plan suffix from such a source-linked Work, not
  arbitrary matching user text. `SubmitFromPlan` now sets `source_context` and
  adds `PlanReferenceInstruction` to the instructions instead.
- `MemoryRequestInstructions` (part of both modes) lets the model pass on the
  owner's own request to forget, restore or erase memory in one
  `MemoryRequestFence` block of its final reply. A view hides that block as it
  hides the proposal block. After the run ends, `client.ApplyMemoryRequests`
  acts on it only for a turn that carried `owner_input`; an erase stays pending
  until `client.ConfirmErase` (see [memory policy](memory-policy.md#forgetting-restoring-and-full-erasure)).
- `client.ExtractMemory(ctx, workspace, session)` extracts what a session said
  since its last extraction: one tool-less Plan run whose header records the
  span, decided by the engine. It reads up to the first run still running.
  `client.ExtractMemoryThrough(ctx, workspace, session, through)` is the bounded
  form for `memory_compaction`: it reads the notice's run while it runs, through
  `through` (the run and the notice's sequence) and no further, without waiting
  for the run to end, so the span is extracted before the summary replaces it.
  The next extraction continues from there.

- `ApplyBrowserDefaults(&request, features)`, called after the mode and grants
  are final, gives a request without a browser selection Biv's default and
  appends `BrowserInstructions` for its selection. With
  `runtime.browser-snapshot.v1` and `runtime.browser-screenshot.v1`
  (`DefaultBrowser`):

  | Run | Modes | `caller` | `max_reads` |
  | --- | --- | --- | --- |
  | Plan | `search`, `fresh` | `plan` | 8 |
  | Work without exec | `search`, `fresh`, `local` | `build` | 16 |
  | Work with exec | `search`, `fresh`, `local`, `dev` | `build` | 16 |

  Priority is `interactive`, and profile mode is never selected. Only a page
  open (and `read_page`, `search_web`, `observe_html`) counts toward
  `max_reads`, so Work takes the engine's maximum for a QA loop that reopens
  its page after each fix. An explicit selection is kept. The
  instructions give Plan the reading rules (snapshot, find and refs, text,
  screenshots only for what the tree cannot show, a new snapshot after a stale
  ref, `browser_wait` conditions, never logged-in browsing). Work also gets
  the visual checks of what it built: desktop and mobile in light and dark,
  zoom by region and scale. With `dev` and exec it gets the dev-server loop:
  `process_start`, open the loopback URL, act and read again, layout,
  contrast, baselines, motion and the console. A relay template gets the Work
  default with `dev`, because its goal grants exec. The goal's Plan runs and
  TASKs inherit that selection, and the engine offers dev tools only to Work
  runs with exec.
- `DecodeBrowserAction(event)` reads a `browser_action` record (see the events
  below).

These helpers add no permissions, session selection or runtime behavior.
The complete original request and events remain unchanged in retained records.

## Three distinct state axes

1. **Product phase:** Plan, plan agreement, Work, review. Biv owns this flow.
2. **Runtime state:** `running`, `completed`, `failed`, `cancelled`, `interrupted`.
3. **Observer state:** connected, reconnecting, disconnected, or local output error.

Finishing Plan does not approve the plan or start Work. Plan agreement is an
application interaction, not a runtime action-approval event. Work is an
explicit new submission with its own request ID, mode and grants. It may use the
same session when workspace/provider/auth/model are unchanged; the core rejects
continuation while a previous run or its descendants are still active.

Closing a view or cancelling its observation context does not cancel the run.
Do not label a network error `failed` or `cancelled` without a core snapshot.
Never show `completed` merely because submission, steering, cancellation, a
tool call or the event HTTP response succeeded.

## Event envelope and preservation

`protocol.Event` exposes `run_id`, `sequence` and `kind`; `protocol.Run` exposes
`id`, `state`, `sequence`, `error` and `failure`. Their custom JSON marshal methods return the
complete original payload, not a reconstruction from those selected fields.
`InstructionReceipt` also preserves its complete original JSON.

`protocol.Run.Failure` is Biv Core's `runtime.run-failure.v1` record of a failed
run: `category`, the stopping `action` with `turn`, `attempt` and `http_status`,
`effects` (`writes`, `commands` and `tasks` started by the run's own tool
calls), `retry_safe` (no counted effect started), `transient` (a same-route
retry may clear it), the reached `limit` (`name`, `value`) and
`retry_after_ms`, and with `runtime.run-failure-reason.v1` the provider's fixed
`reason` code (such as `usage_limit_reached`) and, for a usage limit, `reset_at`.
It is nil for other states and for cores without that
feature. Biv Core's `docs/core-contract.md` defines the fields.

With `runtime.previous-run-record.v1`, Biv Core tells a run that continues a
session when the previous run of that session ended failed, cancelled or
interrupted: state, error, category, turn, limit and effect counts, as
engine-provided system text. Biv's application instructions ask the model to
check the state those effects may have left and to explain that failure from
the record when asked.

For a screen projection, marshal the received record and decode only the known
fields needed by that screen. Keep the original record alongside that view.
Use `json.RawMessage` for opaque subtrees, not `map[string]any` that turns large
integers into floats. A future kind or unrendered native block is still a valid
record and still advances the consumed cursor. Native reasoning signatures
belong to provider state, not decorative screen content.

### Events useful to the first screen

| Kind | Relevant payload | Presentation contract |
| --- | --- | --- |
| `state` | `run.state`, `run.error`, full `run.request` | Authoritative runtime state and recorded request settings |
| `message` | `message.role`, `content`, `tool_calls`, `tool_call_id`, `is_error` | Canonical user/assistant/tool record |
| `text_delta` | `text` | Incremental assistant display; reconcile with the final assistant message rather than append it twice |
| `tool_started` | `tool_call.id`, `name`, `arguments` | Tool started, not completed or approved |
| `instruction_queued` | `instruction.request_id`, `text`, optional `task_message` | Durable queued input; origin may be another agent |
| `instruction_applied` | Same instruction identity plus `message` | Adopted into model context at a safe boundary, not proof the provider processed it |
| `model_request`, `model_metrics` | Turn/attempt, hashes, sizes, duration, nullable first text, success | Per-call observations, not whole-run success |
| `model_recovery` | `recovery.category`, `action`, optional delay | Recovery decision on the same selected route |
| `usage` | Nullable `usage.normalized`, optional `purpose` | Unknown is not zero; compaction and failed attempts are distinct |
| `context_check` | `context.decision`, `reason`, count/budget where present | Continue/compact/reject context decision |
| `compaction_started`, `context_compacted` | Optional checkpoint | Started versus committed context replacement |
| `model_info` | Model metadata and native response | Only present when obtained; not proof of every capability's entitlement |
| `task_spawned`, `team_created`, `task_result` | Child/group receipts | Admission versus terminal-result adoption; parent completion does not imply every child succeeded |
| `memory_projection` | Scope entries, revisions and hash | Pinned reference snapshot, never user approval |
| `process_started` | Process receipt | Process lifetime is separate from the originating run |
| `browser_action` | `protocol.DecodeBrowserAction`: `tool_call_id`, `caller`, `action`, `arguments`, `url`, `path`, `error`, `at`, `elapsed_ms` and one typed summary | One browser tool call; see the table below. `Summary()` is a one-line English label and `Images()` the stored pictures |

`BrowserAction` keeps the record's original JSON (`MarshalJSON`), so fields
and actions this client does not know survive. A known action without an
`error` must carry its summary. An unknown action decodes with no typed
summary.

| `action` | Summary field and its main values | `Summary()` example |
| --- | --- | --- |
| `open` | `page`: `mode` (fresh, local, dev), `requested_url`, `url`, `title`, `view` (`size`, `width`, `height`, `device_scale`, `mobile`, `theme`), `settled`, `blocked_requests`; a dev open also has `server` (`origin`, `port`, `process_id`, `pid`, `run_id`) | `open · dev · http://127.0.0.1:5173/ · mobile · dark · dev server pid 4242` |
| `snapshot` | `snapshot`: `generation`, `lines`, `refs`, `truncated`, `frames`, `sha256` | `snapshot · 40 lines · 12 refs` |
| `find` | `find`: `generation`, `total`, `refs` | `find · 3 matches` |
| `text` | `text`: `source`, `bytes`, `sha256`, `truncated` | `text · main · 1200 bytes · truncated` |
| `screenshot` | `screenshot`: `width`, `height` (pixels), `kind` (viewport, full_page, element, region), `ref`, `clip`, `scale`, `view`, `truncated`, `image` (stored ID) | `screenshot · mobile · dark · 780x1688` |
| `wait` | `wait`: `condition`, `value`, `met`, `elapsed_ms`, `limit_ms` | `wait · text · met · 320 ms` |
| `act` | `act`: `action` (click, hover, type, select, key, scroll), `ref`, `detail`, `settled`, `navigated`, `generation`, `refs` | `act · click · s2e4` |
| `console` | `console`: `since`, `mark`, `total`, `shown`, `errors`, `warnings`, `lost` | `console · 2 errors · 1 warnings` |
| `baseline` | `baseline`: `name`, `status` (saved, same, changed, size_changed), `diff_ratio`, `diff_pixels`, `pixels`, `regions`, `diff` (stored image) | `baseline · home · changed · 1.25% differs` |
| `layout`, `contrast` | `layout` / `contrast`: `checked`, `totals` by finding, `pass` | `layout · fail · 120 checked` |
| `motion` | `motion`: `frames`, `interval_ms`, `moving`, `distinct_frames`, `sheet` (stored image) | `motion · moving · 2 frames` |
| any, failed | `error` | `open failed: nothing listens on port 5173` |

The page bodies (tree, text, console entries, findings) are in the tool result
`message` beside the record, not in it.

Tool results arrive as `message` with role `tool`, correlated by `tool_call_id`;
there is no separate `tool_completed` event. A tool error can be followed by
further model work, so it is not automatically a failed run. Process output
uses the runtime's separate process event stream, not the parent run stream.

## Cursor, completion and reconnect

- Start at `after=0` to read the whole run, including an idempotently returned
  older run. Do not use a snapshot's latest sequence as a substitute for history
  the view has never consumed.
- Resume from the last cursor whose event was successfully applied to local
  view state. `Events` advances its cursor only after `consume` returns nil.
  Merely enqueuing an event into another goroutine is not proof it was applied.
- The transport rejects a different run ID or a non-increasing event sequence.
  Preserve unknown valid kinds even if the view has no dedicated renderer.
- On stream failure, keep the returned cursor and already applied state.
  Reconnection is an explicit observer operation, not a new run submission.
- EOF alone is not completion. Inspect `Snapshot` and compare its sequence with
  the consumed cursor. A newer snapshot means unconsumed history remains.
  The existing CLI only exits successfully when state is `completed` and the
  final snapshot sequence equals its consumed cursor.
- A failed, cancelled or interrupted snapshot is an observed terminal result,
  not a transport success to recolor green.

The existing consumer is `internal/cli/observe.go:follow`; it uses the real
methods above and preserves the cursor in errors. It is a reference for the
contract, not a request for the TUI to print JSON verbatim.

## Concrete interaction sequence

This is a sequence of real available operations, not fabricated provider output:

1. User submits Plan with a new request ID and explicit model/workspace.
   `Submit` returns run A. The view follows A from cursor 0.
2. While A is running, the user submits extra text with instruction ID I.
   `Steer` acknowledges sequence Q. The view identifies the queued row by
   `(A, I)`; HTTP success alone does not mark it applied.
3. The stream contains `instruction_queued` for I, then later
   `instruction_applied` for I. The receipt and replayed queue event refer to
   the same item, not two rows.
4. A completes or fails. A terminal snapshot and consumed cursor establish the
   observed outcome. Pending input on an unsuccessful run is not relabelled
   applied; the core retains it for explicit continuation.
5. After user agreement, Biv may submit Work as run B with a new request ID
   and chosen grants. A successful Plan receipt alone cannot authorize B.
6. If the user cancels B, the view shows cancellation requested until the core
   reports the observed terminal outcome. Detaching the view takes a different
   path and does not send cancellation.

## Still outside the implemented scope

- Separate follow-up task queue, queue edit/remove/reorder.
- A session-tree browser, rewind, image input and reasoning controls.
- Other model providers, local model execution and account-wide billing/quota.

Plan agreement is a Biv product interaction and remains distinct from
runtime per-action decisions. Unsupported
controls should be absent or clearly unavailable, never locally simulated as
successful server operations.
