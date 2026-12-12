# Shared execution service connection

Ordinary Biv commands can prepare the registered shared service on demand.
They do not require a separate runtime command. Biv Core retains service
lifetime, authentication, execution and storage ownership.

The default connection reads
`~/.biv/settings/runtime.json` only when an actual client operation
needs it. Help and invalid commands do not prepare or contact a runtime.
An explicit `--core-socket` remains connect-only and ignores registration.
Without registration, the documented default socket remains connect-only.

`biv setup` creates the registration ([CLI](cli.md)); it is never discovered
from sibling checkouts, legacy accounts or previous profiles. Setup finds
Biv Core next to the `biv` executable, then on PATH (`--biv-core PATH`
overrides), runs its `prepare --request-stdin` with `runtime.prepare.v1` and
`runtime.client-setup.v1` and a setup section (client name `biv`, the two
key files in Biv's config folder, the built-in skill pack), and pins the
build the receipt names. It also pins Biv's own executable
(`biv-core policy install`). The config and pack folders go by their real
paths, so a home reached through a symlink works. Running it again repairs only
what is missing.

```json
{
  "version": 1,
  "executable": "/explicit/build/biv-core",
  "sha256": "exact-sha256-of-that-build",
  "data_dir": "/exact/instance",
  "capability_file": "/home/user/.biv/settings/client.json",
  "management_capability_file": "/home/user/.biv/settings/management.json",
  "expires_at": "2026-12-21T09:00:00Z",
  "skill_pack": "/home/user/.biv/skills/<content hash>",
  "biv_core_version": "development",
  "biv_sha256": "exact-sha256-of-the-pinned-biv"
}
```

A registration written by hand needs only the first five fields, and Biv
never renews or re-pins one without `expires_at`. Before setup, a bare
`biv` says `not set up · run biv setup`, and `biv run` and
`biv plan` print it and exit 3. Nothing pairs on its own.

All paths are exact absolute paths. A missing, changed, invalid or unsupported
registration fails without trying another profile or executable. Biv checks
the executable digest before invoking only `prepare --request-stdin`. It verifies
the responding service's identity, endpoint and the `runtime.prepare.v1` and
`runtime.clients.v1` features.

The selected private capability file contains:

```json
{"version":1,"socket":"/exact/instance/core.sock","token":"opaque-issued-capability"}
```

This client credential is separate from provider credentials. It must be a
private regular file, without symlinks or extra hard links, and bound to the
exact selected socket. Biv never discovers the operator root. An explicit
connection can select its delivery file with
`--core-socket PATH --capability-file FILE`. Tokens do not appear in help,
connection diagnostics or request JSON.

## Command environment

With `runtime.execution-environment.v1`, ordinary local activation captures the
launching terminal's PATH for execution requests. Explicit socket connections
do not forward local PATH, since those paths may belong to a different host.
No other caller environment variables are forwarded by this feature.

Biv Core freezes the effective base PATH for a run. Continuations without a new
snapshot, retries and child work retain that environment. Executable lookup and
launch use the same workspace and PATH; PWD agrees with the actual working
directory. Project `.venv/bin`, `venv/bin` and `node_modules/.bin` are searched
before the frozen base PATH. Newly created project tools become discoverable.
An implicit match through a relative or empty PATH entry is rejected; an
intentional relative executable can be invoked explicitly as `./tool`.

The execution-granted `resolve_command` tool checks availability without running
or installing the program. A missing match means it was not found in this
execution environment, not that it is absent everywhere on the machine.
Startup failures distinguish missing files, non-executable files, unsafe lookup
and other launch failures. A program that starts and exits unsuccessfully keeps
its real exit status; authentication or configuration faults require evidence
from that program. Discovery does not authorize installation, login or deployment.

## Upkeep

Every `biv` start and every `biv run` and `biv plan` keep a set-up
connection, silently when nothing is due:

- Seven days or fewer before `expires_at`, the same setup call renews the
  keys, and Biv reads the key files again. If that fails, the start screen
  says the connection ends in N days and to run `biv setup` to renew it, and
  `biv run` and `biv plan` print `connection ends in N days · biv setup`,
  followed by Biv Core's reason, on stderr.
- A request refused with 401 reads its key file again and is sent once more
  with a new key. A private write is never sent twice.
- A changed Biv Core at the pinned path is checked through the same call and
  pinned again, with one line `Biv Core updated · vX → vY`; while the engine
  waits for running work the line reads `update waits for N running tasks`.
  Biv Core at another path needs `biv setup --biv-core PATH`.
- A changed Biv executable is pinned again as setup pins it, and its skill
  pack replaces the older one.

Successful preparation is cached for that client connection. A failed or
cancelled attempt can be tried later. A missing/refused Unix dial can prepare
the same selected service once again, before an HTTP connection exists.
Ambiguous send or response failures never replay a mutation automatically.
Existing request IDs and observation cursors retain their original meaning.

Image operations send their actual workspace. Steer resolves the selected run's
workspace before uploading an image; delayed TUI uploads retain the original
draft workspace. Merely knowing an image hash does not establish ownership.

`goal-step` bypasses all registration and activation. It requires the runtime's
private inherited descriptor and uses only the provided endpoint and short-lived
read capability. Direct invocation without that descriptor fails before HTTP.

This connection increment does not install a service, change the default engine,
migrate credentials, log into a provider or claim live account acceptance.
