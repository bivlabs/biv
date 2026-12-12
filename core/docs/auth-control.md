# Runtime-owned authentication control

`runtime.auth.v1` advertises the local control protocol. It does not certify
provider entitlement, independent-client support, billing, or live account
acceptance. Authentication is shared per explicitly selected Biv Core instance;
ordinary clients cannot manage accounts.

## Observations and authority

`GET /v1/auth` requires `auth.read` or operator authority. Each entry contains
`provider`, `mode`, `configured`, `binding_id`, `revision`, `auth_state`,
and optional `expires_at` / `last_verified_at`. Operator responses additionally
include `affected_active_work_count`. This counts operations retaining the
binding, not distinct projects; a goal and its admitted run can both retain it.

States are `not_configured`, `unverified`, `refresh_verified`, `reauth_required`
and `recovery_required`. File presence and an operator-provided secret are not
verification. `refresh_verified` and its timestamp prove only that the token
endpoint accepted a refresh, not that a model or billing route is available.
Unknown observations remain absent.

All mutation, mutation-receipt and login-transaction routes require the private
operator capability. Names and `client_id` assertions cannot grant authority.
Normal preparation never returns that capability.

## Keys, logout and receipts

`POST /v1/auth` takes one private JSON body:

```json
{
  "request_id": "set-key-1",
  "expected_auth_revision": 0,
  "provider": "openai",
  "credential": {"mode": "api-key", "access_token": "<private input>"}
}
```

`DELETE /v1/auth/{provider}/{mode}` takes
`{"request_id":"logout-1","expected_auth_revision":1}`. Both return a committed
`{request_id,operation,snapshot,provider_revocation}` receipt. Identical retries
return that original receipt even after restart; changed input conflicts.
Receipt recovery without resupplying a secret is available through
`GET /v1/auth/changes/{request_id}`. A historical receipt never reactivates an
expired, replaced or deleted credential.

Active credential use blocks replacement/logout with HTTP 409,
`code: "auth_in_use"`, and `affected_active_work_count`. Other structured codes
include `revision_conflict`, `request_conflict`, `binding_mismatch`,
`auth_required`, `recovery_required` and `auth_unavailable`. The existing
`error` string remains present.

Local logout removes only the selected local record. The receipt explicitly
says `provider_revocation: "not_performed"`; browser/provider sessions are not
claimed to be revoked.

Explicit refresh remains on `POST /v1/auth/{provider}/refresh`. Its request pins
`binding_id` and `expected_auth_revision`. It refreshes only that binding and
does not replace an account. Concurrent refresh users share the same bounded
attempt; a disconnected observer does not own its lifetime. The receipt reports
the refreshed binding and expiry. This maintenance operation does not use the
set/delete request-receipt contract.

## Login transactions

`POST /v1/auth/logins` takes `request_id`, `provider`,
`expected_auth_revision`, and optional `client_id`. A supplied client ID must
match the sealed caller. Responses identify `login_id`, `state`, `expires_at`,
`sequence`, an authorization URL only while needed, a sanitized error, and a
committed result when available.

Use `GET /v1/auth/logins/{id}` to observe, `DELETE` on that path to cancel, and
`GET /v1/auth/logins/{id}/events?after=N` to replay/follow NDJSON transitions.
The same caller/request ID returns the same transaction; changed input conflicts.
Only one active login per provider is admitted. Different providers can proceed
independently.

States are `queued`, `awaiting_authorization`, `exchanging`, `completed`,
`failed`, `cancelled`, `expired`, and `interrupted`. HTTP acceptance is not
successful login. The core owns its ten-minute lifetime, registered loopback
listener, state/PKCE verification, sole code exchange and credential commit.
The CLI only opens the supplied URL and observes events; it never receives an
authorization code or token from the browser.

The registered callback listens on the runtime's machine. Forwarding a Unix
socket does not also forward that browser callback. An explicitly remote client
must complete the browser step on the runtime host; no callback tunnel or remote
browser launch is created implicitly.

Callbacks reject missing/duplicate/mismatched state and duplicate code values.
An occupied callback listener is reported as `callback_unavailable`, separately
from an unsupported provider flow, and the other listener is left untouched.
The exchanging transition is durable before the one exchange. Cancelling an
observer leaves the login active. Explicit cancellation and expiry close its
listener and fence a late result. Cancellation racing a proven local commit
reports the committed result rather than pretending to roll it back.

Restart never replays an exchange. Public transaction receipts are reconciled
against the access manager's committed `login_<id>` change receipt. Otherwise the
attempt becomes interrupted/unconfirmed. Codes, tokens, PKCE verifier/state and
authorization URLs are not persisted in the login store. Live URLs can be
returned to the authorized observer while the original attempt remains active.

## Execution identity and storage

Admission assigns the public `auth_binding_id` to each new run and goal.
Native session continuation, forks and queued input retain that binding. A
continuation or fork that sets `allow_route_change` instead takes the binding
signed in at admission, and its run records the account change.
An account replacement never makes old work execute under the new account.
Retries retain their original receipt. An independent session can select the
new binding. Readable legacy history without a binding is not silently assigned
to an account; continuation is refused pending the explicit rollout/data decision.

Credential leases span admitted run execution, waiting graph nodes and active
goal workers. Failed admission and terminal work release them. Model inspection
also retains its selected binding during the provider operation.

Encrypted credential record identifiers are unchanged. Each vault's key is in
its `master.key` file, moved there once from the legacy Keychain item (see
operations.md, Vault key file).
`auth-control/auth-state.json` stores private public-metadata snapshots and
secret-free retry evidence. `auth-logins/logins.json` stores public transaction
history. Both are instance-local, bounded, locked, atomically replaced and
fsynced. A prepared but unconfirmed vault mutation quarantines its route.
Malformed committed metadata is preserved and rejected, never guessed or
silently overwritten.

Provider rotation, credential-vault writes and metadata commits are separate
systems. A remote rotation followed by a crash before local preparation can
lose the rotated token. Ambiguous local effects require explicit recovery.
This same-OS-user protocol does not protect against the user rewriting the
private stores.

## Administration CLI and provider support

The administration CLI uses the same HTTP API. `auth set-key`, `login`, `refresh`
and `logout` accept an explicit expected revision; set/delete/login also accept
`--request-id`. `auth login --login-id ID` resumes observation, and adding
`--cancel` explicitly cancels that attempt. Piped key input and terminal echo
suppression remain private input paths.

Biv's ordinary user interface is a separate delivery increment; these
administration commands are not its ordinary setup instructions.

API keys are the documented direct developer authentication paths. Biv Core's
direct native-compatible OAuth adapter for the ChatGPT subscription is not
certified as a general third-party OAuth integration.

Anthropic's terms say Claude Free, Pro and Max sign-in is meant only for
Claude Code and Claude.ai, and that using it in any other product, tool or
service, including the Agent SDK, is not permitted. Biv Core therefore has no
Claude.ai login of its own: the Claude subscription runs
only through the owner's own Claude Code (`runtime.claude-code-switch.v1`, see
core-contract.md). `POST /v1/auth/logins` for `anthropic`, and `POST /v1/auth`,
refresh and delete for `anthropic`/`oauth`, are refused with 409
`own_login_route`. While the Claude Code route is off, `GET /v1/auth` reports
that entry with `code: "claude_code_route_off"`. A Claude login stored by an
earlier release is never read again and is left in the vault untouched. There
is no automatic API-key/billing fallback. Real-account actions remain behind the
separately approved gate.

Primary sources checked on 2026-11-09:

- `https://code.claude.com/docs/en/authentication`
- `https://code.claude.com/docs/en/legal-and-compliance`
