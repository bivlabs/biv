# Read-only doctor

`biv doctor` shows the local and selected-core checks,
reason codes, public observations and remedies. It never prepares a service,
spawns its registered helper, starts tools, invokes a model, logs in, refreshes
authentication, installs dependencies, repairs files or changes grants.

```text
biv doctor
biv doctor --json --features all
biv --core-socket /selected/core.sock --capability-file /delivered/client.json doctor --workspace /core/workspace --features skills,lsp
```

Connection flags precede the command. Doctor accepts `--json`, `--workspace`
and `--features` after the command; the existing global `--workspace` form
also works. An explicit workspace is a path on the core machine and skips
local filesystem inspection. Without it, the current local directory is
checked for existence as a directory. No read/write trial is performed.
`doctor -h`, `help doctor`, command discovery and completion are offline.

An omitted or empty feature selection selects `auth`. `none` selects only
baseline observations, and `all` expands to `auth,skills,lsp,browser`.
Comma-separated selections must contain unique supported names. Order is
always auth, skills, lsp, browser. Unselected features remain `not_checked`;
no feature is silently added.

Local `client.*` checks identify this build, inspect selected public
configuration, inspect the local workspace when appropriate, and probe
endpoint availability and protocol compatibility. A configured registration
does not prove its helper is executable or healthy. Doctor hashes the pinned
Biv Core build and reads its version, and never runs it. An explicit socket ignores unrelated registration.

The public `GET /v1/capabilities` probe uses a direct Unix connection and sends
no capability. Only after Biv Core v1 and `runtime.diagnostics.v1` are
confirmed may doctor read the ordinary capability file explicitly named by
the selected configuration. It never discovers credentials or falls back to
management authority. It then issues `GET /v1/diagnostics` with one exact
workspace and the explicit selected features. The core enforces workspace
`read` permission; auth observations also require `auth.read`.

Core checks cover `runtime.connection`, `runtime.protocol`,
`runtime.configuration`, `workspace`, `auth`, `skills`, `lsp` and `browser`.
Missing, incompatible, inaccessible or unauthorized core observations remain
`not_checked` alongside usable local checks. Lack of service availability
alone is a warning, so an absent core does not destroy the diagnostic report.
Malformed responses and invalid local configuration are explicit errors.
The client validates response scope, feature selection, required check shape,
statuses and public observation fields before displaying core results.
Remedies are trusted text selected from known reason codes; raw HTTP error
bodies, unknown diagnostic fields, login URLs and credentials are discarded.
Existing commands' raw JSON and event preservation are unchanged.

On a registration-based connection, setup checks follow the local ones:
`setup.connection` (the registration and key files and when the connection
ends: `set_up`, `connection_ends_soon` within seven days, `connection_ended`,
`registered_by_hand` without an expiry, or `not_set_up`) and
`setup.biv-core` (the pinned build's path and version: `pinned`,
`biv-core_changed`, `biv-core_missing`, or `biv-core_unpaired` when the
Biv Core setup would pair with now, next to biv or else on PATH, is a
different build; its remedy names the `biv setup --biv-core` command). After the core checks,
`setup.chatgpt` reads the auth observations, `setup.claude_code` says whether
the Claude Code route is on (its sign-in is Claude Code's own and reads only
through the management connection: `biv auth claude-code status`), and
`setup.folder_skills` gives this folder's own skills and their decision; for an
undecided folder with skills its remedy names `biv-core skills folders allow`
and `biv-core skills folders decline` for this folder. Like the rest they only read:
doctor never renews, re-pins or decides.

JSON includes `observed_at`, `workspace`, `client_version`,
`selected_features`, and `checks`; a valid core response also supplies
`core_observed_at`. Each check has `id`, `status`, typed `observed`, `reason`
and `remedy`. Text output labels those same fields. Timestamps describe
observations, not ongoing health. Auth metadata does not prove model access
or billing; browser executable presence does not prove rendering or website
login; LSP counts do not perform a language-server query.

The CLI emits the entire report before returning an error if any check has
status `error`. The executable's existing command error handling then exits
nonzero and writes a short stable message to stderr. JSON stdout remains
one complete parseable report. `warning` and `not_checked` alone return
success. Invalid command syntax or feature names return a usage/input error
without a diagnostic report; output failures also return an error.
Remedies always describe a separate explicit action; displaying one never
performs it.
