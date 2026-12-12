# Shared runtime preparation and client authority

Biv Core owns service lifetime. Clients share one explicitly selected data
directory and Unix socket. Client disconnect, expiry, or capability revocation
ends observation; it does not cancel work already admitted by the runtime.

## Explicit initialization

`biv-core --data-dir DIR init` initializes `DIR/control` for local client
authority. It never reads or migrates provider credentials. `serve`, `start`,
and `prepare` open an existing authority; they never silently replace a missing
or corrupt root. Existing profiles require a separate explicit initialization
decision before using this build. No OS login service is installed.

Protected HTTP operations require an opaque bearer capability. The CLI acts
with this instance's administration key, which only your user account can read;
it reads only this instance's private root.
Low-level `client.New(socket)` remains connect-only and discovers no authority.
Same-user processes that can read the private root can become operator. This
is a protocol boundary, not a sandbox against the same OS user or proof of
authenticated human identity.

`runtime.execution-environment.v1` lets run and owner-shell requests carry an
optional raw `execution_path` without changing registrations or grants. Capture
the caller's PATH automatically only for a confirmed local registered
activation. Connect-only, explicit-socket, remote and unknown-host clients omit
it, preventing one machine's paths from becoming another's execution context.
The engine freezes the effective value after duplicate lookup, inherits it
through continuations and descendants, and derives child cwd/PWD from the
workspace. This transfers no arbitrary environment variables or credentials.
See [the execution contract](core-contract.md) for search order, relative-path
protection, empty values and structured launch errors.

## Preparation protocol

Clients negotiate `runtime.memory-controls.v1` before using conversation memory
modes, source preflight or typed extraction. Its control routes reuse existing
workspace/session authority and applicable memory grants; Registration,
Descriptor and authority-ledger shapes are unchanged. A retained memory scope
never enables recall or learning while the live mode forbids it.
After a mode-control receipt, GET current state separately when recovering a
lost reply: an identical retry returns its historical receipt.
Control rows are kept in the memory ledger in the profile's database. Never
remove or rewrite them: a damaged row or a gap in the ledger's revisions stops
startup. See [conversation controls](memory.md#conversation-controls).

Invoke the configured executable with:

```text
--data-dir /exact/instance prepare --request-stdin
```

Stdin contains one JSON object, at most 4 KiB:

```json
{"version":1,"required_features":["runtime.prepare.v1","runtime.clients.v1"]}
```

Successful stdout contains exactly one JSON receipt:

```json
{
  "version": 1,
  "started": false,
  "runtime": {
    "product": "Biv Core",
    "version": 1,
    "instance_id": "opaque-serving-instance-identity",
    "pid": 123,
    "socket": "/exact/instance/core.sock",
    "data_dir": "/exact/instance",
    "go_version": "reported-build-toolchain",
    "features": ["runtime.prepare.v1", "runtime.clients.v1"]
  }
}
```

`GET /v1/health` and `GET /v1/capabilities` return the runtime object without
authentication. They contain no credential or operator token. Unsupported
versions, unknown request fields, missing required features and incompatible
responding instances fail without a success receipt or replacement instance.
The receipt identifies the responding service, not just a spawned PID.

`start` uses the same preparation path. An inherited preparation lock and the
existing core lock serialize startup. A busy, nonresponding owner is waited for
within the preparation deadline; its socket is not removed and it is not killed.
A cancelled preparation observer does not own the detached runtime. A broken
readiness pipe does not turn a healthy core into a failed run.

## Client sessions

`POST /v1/client-sessions` requires the operator capability. Its JSON body is:

```json
{
  "request_id": "registration-1",
  "client_name": "biv",
  "workspaces": ["/canonical/project"],
  "grants": ["read", "submit", "control", "write", "exec", "auth.read"],
  "expires_at": "2026-11-10T12:00:00Z",
  "max_active_runs": 2,
  "stop_at_left_percent": 20
}
```

`max_active_runs` (0 to 64) and `stop_at_left_percent` (0 to 99) are optional
limits for this client's submissions; 0 or absent means none. They are part of
the canonical registration, so a retry must repeat them, and they appear in the
client descriptor. A build without `runtime.client-limits.v1` cannot open a
ledger holding a registration with limits (`ErrCorrupt`). Every run, goal and
follow-up the client submits records its `client_id` (`runtime.run-client.v1`).
See [the core contract](core-contract.md#owner-quit).

Workspaces must be exact canonical absolute paths. A parent does not authorize
children or siblings. The one exception is owner scope: `"workspaces": ["/"]`
exactly authorizes every canonical absolute workspace (symlink aliases are
still refused); `"/"` with any other entry is invalid. It is meant for the
owner's interactive client; other agent clients keep exact scopes. Expiry is bounded to 30 days. Names are display metadata;
`operator`, `admin`, and undelegable grant names cannot elevate a registration.
The private response is `{ "token": "...", "client": { ... } }`. It must be
delivered through a private channel, never copied into logs, model inputs,
readiness output, or a public registration file.

Identical canonical retries with the same request ID return the same credential,
including after restart. Changed payloads conflict. Revocation or expiry is not
undone by re-delivery. `DELETE /v1/client-sessions/{id}` durably revokes a client;
it requires operator authority and is idempotent.

`POST /v1/client-sessions/setup` (`runtime.client-setup.v1`, operator only)
takes `{"client_name":"..."}` and returns the client's owner-scope task and
management capabilities, issuing a new pair when either is missing or has 7
days or fewer left: `{"status":"created"|"renewed"|"unchanged","expires_at":...,
"task":{"token":...,"client":{...}},"management":{...}}`. `prepare` uses it
to write a client's delivery files
([client setup](core-contract.md#client-setup-through-prepare)); the response
is private delivery like registration.

The administration CLI exposes `client register --request-stdin` and
`client revoke ID`. Registration stdout is an explicit private delivery surface.
Normal Biv commands use their selected client delivery file instead.

Delegable grants are `read`, `submit`, `control`, `write`, `exec`,
`memory.workspace.read`, `memory.workspace.write`, `memory.user.read`,
`memory.user.write`, `auth.read`, `billing.api-key` and `manage`. `manage`
requires owner scope (`["/"]`); with it a client may use the management routes
(authentication changes and logins, the Claude Code switch, recovery, skill
root reloads, pack roots, folder skill decisions, the model roster and
diagnostic bodies). Registration, revocation, client setup, global shutdown and
API-key goal assignment remain operator operations. A build without
`runtime.client-setup.v1` cannot open a ledger holding a `manage` registration
(`ErrCorrupt`), as with `billing.api-key`. Without `billing.api-key`, submission cannot select
API-key billing; with it, a request may explicitly name `auth: "api-key"`
inside its workspaces. No route ever falls back to another auth or billing mode.
No submission acquires write, exec, or memory authority beyond its grant. Per-run budgets, approval rules and workspace tool restrictions still
apply independently.

Both additions are advertised as `runtime.clients.owner-scope.v1`; require it
before registering either. An older build replays an `["/"]` registration as the
exact path `/` only, and refuses to open a ledger holding `billing.api-key`
(`ErrCorrupt`): it treats the whole authority as corrupt.

Every registered route is classified explicitly. Unknown classifications deny
access. ID lookups use the stored resource's workspace and goal ancestry, rather
than caller-supplied scopes. Lists filter inaccessible records. Raw memory source
reads also check the source workspace/run. Revocation closes active observation
streams without cancelling admitted work.

Goal recovery inspection requires control/read authority for the goal and read
authority for each bound run, descendant and memory/evidence scope. Creation,
historical replay and exact-reference resume repeat those checks; goal-only read
access never gains the private proof through a general event or memory-source
response. The engine checks the authorized source set again under its admission
lock. `runtime.goal-recovery-review.v1` changes no Registration, Descriptor or
authority-ledger shape, and its historical allowed actions are not grants.
Final recovery writes take the engine admission lock, then the authority store
lock, then the goal journal lock. The authority guard checks current validity
and request cancellation, and covers only the durable append. This includes
operator HTTP callers. Revocation that wins first prevents the write; a commit
that wins first is durable before revocation acknowledges. Observation, engine
reentry, policy dispatch and cancellation processing never run under this guard.

Ordinary work result and pending-item requests use `runtime.work-disposition.v1`.
The pending view and explicit resume check every original and attempted source's
current read scope. Removing the optional field on a reused request ID does not
bypass the original request's authorization or conflict rule. New C3 admission
uses the same authority guard around the prepared run-journal append, with
dispatch after release. The result is a model report, not an approval or a new
grant. See [work results and pending items](work-disposition.md).

## Images and policy subprocesses

Scoped clients upload/read images with `?workspace=/canonical/project`.
Ownership is established by supplied validated bytes, persisted per exact
workspace/image pair. An authorized native image-generation result uses the
same scoped storage after exclusive workspace publication; it grants no access
to other workspaces. Knowing a global content hash does not authorize reads or
attachment. Legacy unscoped bytes remain operator-only until explicitly supplied
to a workspace through the upload contract.

Runtime goal policies receive short-lived `read` and `memory.workspace.read`
capabilities for one workspace and goal. A separate anonymous pipe delivers the
token; `BIV_CORE_POLICY_CAPABILITY_FD` contains only its descriptor number.
The token is absent from argv, normal environment values, stdin JSON and journals.
Invocation completion, failure, cancellation, expiry and store close release it.
Policy readers can access their goal's runs, its pinned intent ID, and workspace
memory; they cannot mutate work or read other goals, drafts, queues or user memory.
The runs their goal started, those runs' descendants and the goal's source runs
are readable whatever memory scope they used (a goal run with `memory_scope:
"all"` included), because the goal's creator admitted that scope. Any other
run still needs the memory read grant for its scope, and memory routes
(`/v1/memory`, gate recall, conversation search) keep their rules: a gate may
cite only a run whose memory scope the capability reads.

See `internal/control/API.md` for durability, corruption and rollback limits.
Provider login transactions and the Biv authentication interface are separate
delivery increments; these feature names do not advertise them.
