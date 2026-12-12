# From HTTP routes to connection methods

This table tracks the frozen [HTTP contract](../docs/core-contract.md) against the connection protocol. Each row names the group responsible for the behavior and its destination in [the method catalog](methods.go), not a wire-compatible alias. Notifications describe what the engine sends after attach; they are not requests a screen can call. `dropped:` retires a redundant endpoint, not its underlying behavior. `later:` names a proposed method, not an implemented API. Existing workspace, grant, revision and replay constraints still matter at cutover.

| HTTP route | Group | Methods | Migration note |
| --- | --- | --- | --- |
| `GET /v1/health` | session | session/initialize | A successful handshake establishes liveness and identifies the engine version; it is not a PID lookup. |
| `GET /v1/capabilities` | session | session/initialize | `biv/1` implies every method of its release; the handshake's feature list carries only later additions, instead of fetching the runtime flag list. |
| `POST /v1/client-sessions` | session | - | later: `session/registerClient` issues an operator-authorized workspace capability; initialization grants nothing. |
| `DELETE /v1/client-sessions/{id}` | session | - | later: `session/revokeClient` invalidates a credential, not just its current connection. |
| `POST /v1/client-sessions/setup` | session | - | later: `session/setupClient` pairs or renews task and management capabilities for private delivery. |
| `GET /v1/images/{id}` | session | blob/read | Read the referenced image bytes in chunks; carry the descriptor with the attachment. |
| `POST /v1/images` | session | - | later: `blob/upload` accepts scoped image bytes and issues an attachment reference; reading a blob cannot create it. |
| `GET /v1/runs` | thread | thread/list, thread/read | List visible conversations, then page their turns rather than returning a flat array of runs. |
| `GET /v1/runs/{id}` | thread | thread/read | Locate the run's turn in its thread and read its state and items. |
| `GET /v1/sessions/labels` | thread | thread/list, thread/updated | Workspace thread titles replace a separate list of labels. |
| `POST /v1/sessions/labels` | thread | - | later: `thread/rename` changes the title against the revision shown; a thread update is only a notification. |
| `GET /v1/sessions/{id}/export` | thread | thread/export | Export one conversation as a blob instead of streaming retained journals directly; preserve the requested export format at migration. |
| `POST /v1/sessions/import` | thread | - | later: `thread/import` creates a new conversation from an export without executing its contents or copying grants. |
| `GET /v1/inputs` | thread | - | later: `thread/inputHistory` returns distinct typed prompts and instructions across readable conversations, newest first. |
| `GET /v1/drafts` | thread | - | later: `thread/readDraft` retrieves unsent composer contents by workspace and optional conversation. |
| `PUT /v1/drafts` | thread | - | later: `thread/saveDraft` saves text and attachments against the draft revision without starting work. |
| `GET /v1/intents` | thread | - | later: `thread/listIntents` lists independent intent records in the workspace, not conversations. |
| `GET /v1/intents/{id}` | thread | - | later: `thread/readIntent` selects the current or specified revision of an intent. |
| `POST /v1/intents` | thread | - | later: `thread/changeIntent` records a revision that future turns can pin without changing an admitted turn. |
| `POST /v1/runs` | turn | turn/start | Submit work on a thread with a retry key; create or fork the thread first for a new conversation or branch. |
| `POST /v1/runs/{id}/cancel` | turn | turn/stop | Stop the identified execution, not the connection or a pending RPC. |
| `POST /v1/runs/{id}/instructions` | turn | turn/steer | Admit a follow-on instruction for the running turn to adopt at a safe boundary. |
| `GET /v1/queues` | turn | - | later: `turn/readQueue` returns waiting follow-ups, pause state and revision; they are not running turns. |
| `POST /v1/queues` | turn | - | later: `turn/changeQueue` mutates the follow-up queue against its revision without starting or steering a turn. |
| `GET /v1/queues/events` | turn | - | later: `turn/queueUpdated` publishes queue revisions and changes on the shared replay stream. |
| `POST /v1/sessions/dequeue` | turn | - | later: `turn/recallInput` returns unapplied input and queued follow-ups in order without stopping execution. |
| `POST /v1/sessions/interrupt` | turn | - | later: `turn/recallInput` needs a stop option that atomically interrupts and returns withdrawn inputs. |
| `POST /v1/workspaces/quit` | turn | - | later: `turn/quitWorkspace` stops the caller's sessions and pauses their goals and queues together; disconnect does none of this. |
| `GET /v1/work/pending` | turn | - | later: `turn/listPendingWork` pages unresolved work from completion audits, including exact resume references. |
| `POST /v1/runs/{id}/reviews` | turn | - | later: `turn/review` records a bounded workspace diff and selected checks against the review target. |
| `POST /v1/runs/{id}/acceptances` | turn | - | later: `turn/accept` accepts an unchanged reviewed target; turn completion alone is not acceptance. |
| `GET /v1/runs/{id}/events` | item | item/started, item/delta, item/completed | Follow messages, tools and evidence as items; turn boundaries have separate notifications and reconnect uses the engine-wide cursor. |
| `GET /v1/runs/{id}/approvals` | approval | - | dropped: the attach snapshot supplies pending approvals, and approval resolution reports expiry. |
| `POST /v1/runs/{id}/approvals` | approval | approval/decide, approval/resolved | Decide only the displayed revision and hash; notify other screens of the decision. |
| `GET /v1/runs/{id}/questions` | approval | - | dropped: the snapshot supplies pending questions, notifications track answers, and thread history retains completed items. |
| `POST /v1/runs/{id}/answers` | approval | question/answer, question/answered | Answer a specific question revision without granting an action. |
| `POST /v1/runs/{id}/lsp-reviews` | approval | - | later: `approval/reviewEdit` runs the language query and records selectable hashed edits before any decision. |
| `POST /v1/runs/{id}/lsp-decisions` | approval | approval/decide | Bind the selected edit set to the displayed hash; an approval does not waive write grants or document-version checks. |
| `GET /v1/proposals` | approval | - | later: `question/listProposals` reads the workspace inbox by stable proposal key, including previously dispositioned entries. |
| `POST /v1/proposals/state` | approval | - | later: `question/setProposalState` changes an inbox entry against its expected state; this is not an execution approval. |
| `GET /v1/runs/{id}/proposals` | approval | - | later: `question/readProposalReports` retrieves recorded reports bound to a run's answer and intent, not pending questions. |
| `POST /v1/runs/{id}/proposals` | approval | - | later: `question/recordProposals` attaches suggestions to an immutable answer without enqueuing them. |
| `GET /v1/goals` | goal | - | later: `goal/list` lists goals visible in the caller's scope. |
| `POST /v1/goals` | goal | - | later: `goal/start` admits durable work with its own identity and execution limits. |
| `GET /v1/goals/{id}` | goal | - | later: `goal/read` reads one goal's state and progress. |
| `GET /v1/goals/{id}/events` | goal | - | later: `goal/updated` delivers goal changes over the attached connection rather than opening a per-goal stream. |
| `GET /v1/goals/{id}/activity` | goal | - | later: `goal/activity` returns the goal's activity record rather than just current state and progress. |
| `POST /v1/goals/{id}/controls` | goal | - | later: `goal/control` preserves revision-bound pause, resume and note actions; `goal/stop` covers only stopping. |
| `POST /v1/goals/{id}/recovery-review` | goal | - | later: `goal/reviewRecovery` inspects interrupted effects and issues a review for resume without rerunning anything. |
| `GET /v1/runs/{id}/tasks` | goal | - | later: `task/list` lists the parent turn's child tasks with their reserved budget. |
| `GET /v1/runs/{id}/tasks/{task}` | goal | - | later: `task/read` reads a child and `task/updated` reports its terminal update instead of blocking the read; its output lives in its own thread. |
| `POST /v1/runs/{id}/tasks/{task}/cancel` | goal | - | later: `task/cancel` cancels a descendant task in the caller's tree. |
| `POST /v1/runs/{id}/tasks` | goal | - | later: `task/start` admits a child under a parent's grants and budget; a new thread alone has no such parent. |
| `POST /v1/runs/{id}/teams` | goal | - | later: `task/startTeam` admits a bounded group and reports partial admission as a group. |
| `POST /v1/runs/{id}/task-messages` | goal | - | later: `task/send` delivers attributed input between related runs, not a user instruction. |
| `GET /v1/runs/{id}/graphs` | goal | - | later: `task/listGraphs` lists dependency graphs belonging to a run, not its individual children. |
| `GET /v1/runs/{id}/graphs/{graph}` | goal | - | later: `task/readGraph` returns node dependencies, states and terminal cursors for one graph. |
| `POST /v1/runs/{id}/graphs` | goal | - | later: `task/startGraph` durably admits dependency-ordered work before nodes can run. |
| `POST /v1/runs/{id}/graphs/{graph}/cancel` | goal | - | later: `task/cancelGraph` stops the graph and descendants as a unit, including waiting nodes. |
| `GET /v1/scheduler` | goal | - | later: `task/schedulerStatus` observes workspace admissions and resource pools, not tasks or provider quota. |
| `POST /v1/runs/{id}/processes` | process | - | later: `process/start` starts a managed command for a run, keeping ownership, lifetime and pipe versus PTY selection at admission. |
| `POST /v1/shell` | process | - | later: `process/start` starts the user's shell command directly in the workspace with stdin closed; it is not submitted to the model. |
| `GET /v1/processes` | process | - | later: `process/list` lists visible process records. |
| `GET /v1/processes/{id}` | process | - | later: `process/list` selects the record by ID from the scoped list and `process/updated` follows its state changes. |
| `GET /v1/processes/{id}/events` | process | - | later: `process/output` and `process/updated` follow stdout, stderr and lifecycle changes on the shared connection. |
| `POST /v1/processes/{id}/stdin` | process | - | later: `process/write` queues ordinary input by retry key; an explicit EOF needs its own representation, distinct from empty text. |
| `POST /v1/processes/{id}/cancel` | process | - | later: `process/stop` stops the process, not the turn that started it. |
| `POST /v1/processes/{id}/resize` | process | - | later: `process/resize` changes PTY dimensions and reports whether the resize applied. |
| `GET /v1/processes/{id}/secret-prompt` | process | - | later: `process/secretPrompt` identifies a fresh non-echoing terminal prompt before private input. |
| `POST /v1/processes/{id}/secret-input` | process | - | later: `process/sendSecret` writes one private line without retaining or replaying its value. |
| `GET /v1/processes/{id}/secret-receipts/{request}` | process | - | later: `process/secretReceipt` resolves an uncertain private write by request ID without resending it. |
| `GET /v1/memory` | memory | - | later: `memory/list` and `memory/search` browse scoped records or run a text/related query, honoring the visibility of inactive records. |
| `GET /v1/memory/{id}` | memory | - | later: `memory/list` selects the current note by ID within its scope. |
| `POST /v1/memory` | memory | - | later: `memory/put` creates or revises a scoped note, with revision checks and ordinary retraction distinct from suppressing future recall. |
| `POST /v1/memory/forget` | memory | - | later: `memory/forget` forgets a record and keeps restore and forgotten-text markers, not just the ID case. |
| `GET /v1/memory/{id}/history` | memory | - | later: `memory/history` reads ledger revisions rather than the current note. |
| `GET /v1/memory/{id}/sources/{index}` | memory | - | later: `memory/readSource` reads original run or goal evidence by revision and index, with source authorization. |
| `GET /v1/memory/conversations` | memory | - | later: `memory/searchConversations` searches authorized ended-run text, not memory notes. |
| `POST /v1/memory/proposals` | memory | - | later: `memory/decideProposal` validates extraction evidence and records a decision instead of writing arbitrary note text. |
| `GET /v1/memory/applicability` | memory | - | later: `memory/readApplicability` reads shared-memory decisions for a fixed local revision in a management conversation. |
| `POST /v1/memory/applicability` | memory | - | later: `memory/changeApplicability` records a decision against its original basis and returns its receipt. |
| `GET /v1/memory/controls` | memory | - | later: `memory/readControl` reads the effective memory policy for one conversation. |
| `POST /v1/memory/controls` | memory | - | later: `memory/changeControl` changes the conversation's recall and extraction policy within the caller's grants. |
| `POST /v1/memory/sources/eligibility` | memory | - | later: `memory/sourceEligibility` checks whether sources may be used without returning their text. |
| `POST /v1/memory/gate` | memory | - | later: `memory/recallAtGate` builds a decision-point reminder from authorized intent and boundaries. |
| `POST /v1/memory/erasures` | memory | - | later: `memory/erase` previews the scope and requires its confirmation token before masking records and journal text. |
| `GET /v1/auth` | account | auth/status, auth/updated | Read sign-in state and follow changes; keep credential modes and management-only details scoped. |
| `POST /v1/auth` | account | - | later: `auth/setCredential` saves supplied credentials against a revision; browser sign-in takes no secret input. |
| `DELETE /v1/auth/{provider}/{mode}` | account | auth/logout | Remove the selected credential; preserve mode selection and revision checks so other credentials stay intact. |
| `POST /v1/auth/{provider}/refresh` | account | - | later: `auth/refresh` explicitly refreshes the named OAuth binding only if its revision still matches. |
| `GET /v1/auth/changes/{id}` | account | - | later: `auth/changeReceipt` retrieves a prior mutation's receipt by ID without submitting its credential again. |
| `GET /v1/auth/claude-code` | account | - | later: `auth/routeStatus` reports installation, executable, terms and route settings as well as sign-in. |
| `POST /v1/auth/claude-code` | account | - | later: `auth/configureRoute` switches the subscription adapter with explicit terms acceptance; it does not log anyone in or out. |
| `POST /v1/auth/logins` | account | auth/login | Begin an engine-owned login transaction and return its ID and authorization URL. |
| `GET /v1/auth/logins/{id}` | account | - | later: `auth/loginStatus` retrieves a particular transaction, not just the provider's current sign-in state. |
| `GET /v1/auth/logins/{id}/events` | account | auth/updated | Deliver sign-in outcomes over the shared stream; preserve login identity and intermediate progress when migrating the transaction. |
| `DELETE /v1/auth/logins/{id}` | account | auth/cancel | Cancel a pending login by transaction ID without logging out an account. |
| `GET /v1/models` | account | model/list | Select a model's metadata for the authorized route; preserve inspection details beyond its label and efforts. |
| `GET /v1/models/catalog` | account | model/list | List models and supported efforts for the signed-in route; distinguish advertised availability from roster membership. |
| `GET /v1/models/roster` | account | - | later: `model/readRoster` returns the ordered, curated choices even when the provider does not advertise them. |
| `PUT /v1/models/roster` | account | - | later: `model/replaceRoster` replaces operator curation, not the model selected for one slot. |
| `GET /v1/models/default` | account | model/list | Represent the optional pin for new work as the default slot, not as an engine-imposed route. |
| `PUT /v1/models/default` | account | model/select | Select the pinned subscription model and effort for the default slot. |
| `DELETE /v1/models/default` | account | - | later: `model/clearDefault` unpins the preference without selecting a replacement model. |
| `GET /v1/models/slots` | account | model/list | Return named role selections; the old slot policy also describes fallback routes and limits. |
| `PUT /v1/models/slots` | account | - | later: `model/replaceSlots` replaces the complete policy including fallbacks and thresholds; individual selections are not equivalent. |
| `GET /v1/quota` | account | quota/read, quota/updated | Read observed subscription windows and receive new observations. |
| `GET /v1/quota/query` | account | - | later: `quota/query` refreshes stale data from a selected subscription instead of only returning observed windows. |
| `GET /v1/usage` | account | quota/usage | `quota/usage` reports Biv's own estimated plan use per local day and per conversation, with partial token sums split by lead, helpers and other work; it does not measure remaining quota or bill. |
| `GET /v1/skills` | extension | - | later: `extension/list` lists the workspace-visible catalog and selects entries of kind skill. |
| `GET /v1/skills/{scope}/{id}` | extension | - | later: `extension/readDocument` retrieves the exact scoped skill document, not catalog metadata. |
| `GET /v1/skills/check` | extension | - | later: `extension/check` checks fresh discovery, compatibility and selected content hashes. |
| `POST /v1/skills/reload` | extension | - | later: `extension/replaceRoots` replaces approved discovery roots against their revision, not an entry's enabled bit. |
| `GET /v1/skills/packs` | extension | - | later: `extension/listPackRoots` lists registered pack directories, including roots with no catalog entries. |
| `POST /v1/skills/packs` | extension | - | later: `extension/changePackRoots` adds or removes a runtime-wide directory. |
| `GET /v1/skills/folders` | extension | - | later: `extension/folderStatus` returns the folder's skills and its allowed, declined or undecided state. |
| `POST /v1/skills/folders` | extension | - | later: `extension/setFolderConsent` records consent by canonical folder, not trust in one extension fingerprint. |
| `GET /v1/lsp` | extension | - | later: `extension/listLanguageServers` lists visible live server instances, not installed extensions. |
| `POST /v1/lsp` | extension | - | later: `extension/startLanguageServer` launches a workspace instance and identifies even a failed initialization. |
| `GET /v1/lsp/{id}` | extension | - | later: `extension/readLanguageServer` returns a specific instance's runtime state. |
| `DELETE /v1/lsp/{id}` | extension | - | later: `extension/stopLanguageServer` terminates one instance and returns its state without disabling an extension. |
| `POST /v1/lsp/{id}/query` | extension | - | later: `extension/queryLanguageServer` returns read-only language evidence or proposed edits, including native errors. |
| `POST /v1/editors` | extension | - | later: `extension/startEditor` opens an engine-owned editing session for a draft. |
| `GET /v1/editors` | extension | - | later: `extension/listEditors` finds pending editor candidates for a workspace and conversation. |
| `GET /v1/editors/{id}` | extension | - | later: `extension/readEditor` reads an editing session and its candidate state. |
| `POST /v1/editors/{id}/finish` | extension | - | later: `extension/finishEditor` imports the candidate against its hash and the draft revision. |
| `DELETE /v1/editors/{id}` | extension | - | later: `extension/discardEditor` discards a terminal candidate without importing it. |
| `GET /v1/resources` | preview | - | later: `computer/resources` measures the engine host for the workspace; screen-control availability is not resource usage. |
| `GET /v1/workspaces/inspect` | preview | - | later: `preview/inspectWorkspace` observes workspace entries without opening a file or local page. |
| `GET /v1/workspaces/paths` | thread | thread/paths | Rank a conversation's folder for an @ mention, or list its top level for an empty query; the folder comes from the conversation, not the caller, and completion inside a subfolder by prefix is not carried over. |
| `GET /v1/diagnostics` | admin | - | later: `admin/checkReadiness` inspects scoped runtime, workspace and feature readiness; the daily failure list is not a health check. |
| `GET /v1/diagnostics/bodies/{id}` | admin | - | later: `admin/readDiagnosticBody` retrieves a management-only masked provider response by reference. |
| `GET /v1/diagnostics/failures/summary` | admin | admin/diagnostics | Read failures for a local day; retain the engine's aggregate and recovery statistics when migrating the report. |
| `GET /v1/recovery` | admin | admin/recovery | Report quarantined journals; the old report also distinguishes records already released. |
| `GET /v1/workspaces/holds` | admin | - | later: `admin/workspaceHolds` exposes scoped recovery blockers and release eligibility, not the operator's global quarantine list. |
| `POST /v1/recovery/releases` | admin | - | later: `admin/releaseJournal` authorizes and records release of a proven damaged record; reading quarantine changes nothing. |
| `POST /v1/shutdown` | admin | admin/shutdown | Stop the engine explicitly under operator authority; closing a screen leaves it running. |
