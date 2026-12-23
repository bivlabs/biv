# Authentication in Biv

Authentication belongs to the explicitly selected Biv Core instance and is
shared by its clients. Biv sends typed HTTP requests; Biv Core owns the
credential store, browser callback, exchange and commit. A configured record is
not proof of account entitlement, model access or billing.

Ordinary task capability delivery stays in `capability_file`. Management uses
the separate `management_capability_file` of the version 1 `runtime.json`
registration. `biv setup` writes it with a capability that holds
Biv Core's manage grant; a registration written by hand may name a delivery
that holds the operator key instead, and Biv works with either. This is a
separate private delivery, never discovered from `operator.root`. The delivery file uses the same endpoint-bound JSON envelope:

```json
{"version":1,"socket":"/absolute/selected/core.sock","token":"<private management capability>"}
```

The file must be owned by the current user, regular, private (0600), not a
symlink or multiply linked file. Do not put its token in argv or environment.
Biv reads it only for an explicit management action. An invalid configured
delivery fails without falling back. Normal task submission never uses it.

In a terminal, `biv setup` asks once to sign in to ChatGPT when it is not
signed in, and turns the Claude Code route on after its terms with one `y`
([CLI](cli.md)).

For a connect-only endpoint, supply both `--core-socket /absolute/core.sock`
and `--management-capability-file /absolute/private-delivery.json`.
Registration remains the only existing preparation path. No auth command starts
a helper for malformed arguments, launches a browser or starts a provider
process. Management actions require the `runtime.auth.v1` feature; unrelated
task operations do not.

`biv auth status` reads public auth metadata through the configured management
client, or the ordinary task client when management is absent. It includes
revision, binding, auth state and optional timestamps.
It does not infer account names or verification from file presence.
The screen's `/login` and `/logout` use configured management authority;
startup observations continue using the ordinary task client.

On the screen, `/login` offers the two subscriptions, ChatGPT and Claude; the
arrows choose and Enter signs in. Claude first shows its terms until Claude Code
is installed and they are accepted; Enter accepts them. While the sign-in page
is open, Enter copies its address and Esc cancels the sign-in. `/logout` offers
the connected subscriptions, and Enter removes the chosen one's local record.
The screen takes no API key. Biv launches no browser; with
`runtime.auth-login-browser.v1` the engine opens the sign-in page itself.
Management results
never replace the ordinary task client.

For the commands below, add your connection flags before `auth` when selecting
an explicit socket. Every new key, login and logout requires a new request ID
and the revision you observed:

```text
biv auth set-key --provider openai --request-id key-change-1 --expected-revision 0 --stdin
biv auth change --request-id key-change-1
biv auth login --provider openai --request-id login-1 --expected-revision 0
biv auth login --login-id LOGIN_ID --after 2
biv auth login --login-id LOGIN_ID --detach
biv auth login --login-id LOGIN_ID --cancel
biv auth logout --provider openai --mode api-key --request-id logout-1 --expected-revision 1
```

`set-key --stdin` requires a pipe or private file as stdin, never a terminal
that would echo the key. It accepts one printable ASCII key of at most 16 KiB
with an optional final newline. Keys cannot be supplied in flags or environment.
Owned input and encoded request buffers are cleared on return; no draft,
receipt or error contains the input key. Go and the OS transport may retain
internal copies beyond Biv's owned buffers.

Before changing a record, Biv prints its selected route, current revision
and affected active work count to stderr. The runtime enforces the revision
again at commit. An active binding blocks replacement or logout; Biv never
cancels other work to force a change. Existing work retains its binding;
independent future work can use the new binding.

A lost response is an unknown outcome, not permission to repeat the write.
Use `auth change --request-id ID` to obtain the committed metadata receipt
without supplying the key again. A missing receipt does not prove that a
partially prepared mutation is safe to repeat. Recovery-required results need
explicit runtime administration. Biv never automatically resends a key.

Login asks the runtime to open the authorization page in the browser
(`runtime.auth-login-browser.v1`) and still prints the URL for manual use. The callback is
on the runtime host; forwarding a socket does not forward that callback.
Acceptance means the transaction started, not that login succeeded. Observe
until `completed`, `failed`, `cancelled`, `expired` or `interrupted`.
`--detach` prints the current observation. Reconnect by login ID and the last
observed event sequence. Interrupting an observer only disconnects it; only
`--cancel` explicitly cancels the transaction. If the initial start response
was lost, the same caller/request/revision can recover the original transaction
through the runtime's start contract; no browser exchange is replayed by Biv.

Logout deletes only the selected local record. Receipts explicitly report
`provider_revocation: "not_performed"`; browser and provider sessions are not
claimed to be revoked. No automatic provider or API-key billing fallback exists.
Provider subscription-login support remains governed by the provider's terms
and Biv Core's documented compatibility boundary, not by successful local
fixture tests.

## Claude subscription through Claude Code

With `runtime.claude-code-switch.v1` the Claude subscription (`anthropic`,
`oauth`) runs only through the user's own Claude Code, and the engine turns that
route on and off while it serves. The command below and the screen's `/login`
for Claude ([tui](tui.md)) use the management connection, the same authority as
a login:

- `biv auth claude-code status` prints the engine's status as JSON:
  `installed`, `executable`, `version`, `enabled`, `signed_in`, `directory`,
  `sign_in_command`, `sign_in` (`argv`, `env`), `terms_notice`, `terms_url`,
  and `install_url` while Claude Code is missing.
- `biv auth claude-code enable --accept-terms` turns the route on and prints
  the status. Without `--accept-terms` it prints the terms notice and link on
  stderr, changes nothing and exits refused. When Claude Code is missing it
  prints the install link.
- `biv auth claude-code disable` turns the route off. Runs already admitted
  keep the route they started on.

Biv Core looks for `claude` on its own PATH, which does not read your shell's
start-up files, then where Claude Code's installers and the Node version
managers (nvm, fnm, Volta, asdf, mise) put it. When it finds none, `enable` and
`biv setup` give it the path of the one this terminal runs.

Claude Opus 5.6 and Sonnet 5.6, which Biv's recommended slots use, need Claude
Code 2.1.354 or later. `biv setup` says when yours is older and prints the
command that updates it, and a run Anthropic refuses for that reason says so.
Claude Code's stable channel can be about a week behind a new model. Homebrew's
`claude-code` follows that channel; `claude-code@latest` follows the latest one.

An engine without the feature exits unsupported. Biv Core keeps no Claude
token for this route: a browser login for `anthropic` and every stored
credential operation on `anthropic`/`oauth` are refused with
`own_login_route`, and while the route is off every Claude subscription run is
refused with `claude_code_route_off`. Claude Code signs itself in; the screen
runs that sign-in on this terminal.
