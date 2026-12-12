# Read-only diagnostics

`GET /v1/diagnostics?workspace=ABSOLUTE_PATH&features=auth,skills,lsp,browser`
is advertised as `runtime.diagnostics.v1`. It requires the existing `read`
grant for the exact workspace. Goal-policy capabilities cannot use this
workspace-wide view. Authentication observations additionally require
`auth.read`; otherwise that check is `not_checked` without inspecting the vault.

Omitting `features` selects `auth`. An explicit empty `features=` selects only
the baseline checks. The four supported names are `auth`, `skills`, `lsp`, and
`browser`; duplicate names, repeated feature parameters and unknown names are
rejected. Results order the selected names by that fixed catalog.

The response is:

```json
{
  "observed_at": "2026-11-10T00:00:00Z",
  "workspace": "/example/workspace",
  "selected_features": [],
  "checks": [
    {
      "id": "runtime.connection",
      "status": "ok",
      "observed": {"state": "serving", "instance_id": "EXAMPLE"},
      "reason": "serving",
      "remedy": ""
    }
  ]
}
```

The example omits the other checks. Every response includes these baseline
checks and all four optional feature entries:

| ID | Observation |
| --- | --- |
| `runtime.connection` | This handler's serving instance, not another machine or endpoint |
| `runtime.protocol` | Advertised protocol version and supported features; clients compare their requirements |
| `runtime.configuration` | Whether this workspace has a recovery hold; this grants no execution permission |
| `workspace` | The selected path exists and is a directory; no read/write trial or workspace command |
| `auth` | Public stored state and current presence for the OpenAI OAuth/API-key and Anthropic API-key routes; the Claude subscription's state through Claude Code |
| `skills` | Counts of available and unavailable descriptors under the supported workspace/user roots |
| `lsp` | Counts of current records for this exact workspace; no server startup or query |
| `browser` | Public configuration is readable and its configured executable exists; no browser startup |

`observed` is an allowlisted object. It may contain `state`, `instance_id`,
`protocol_version`, `runtime_features`, `authentication`, `counts`,
`configured`, and `executable`. Counts contain `total`, `available`, and
`unavailable`. Authentication entries contain `provider`, `mode`, nullable or
omitted `configured`, `state`, and optional `expires_at`/`last_verified_at`,
`route` and `claude_code`.
An unobserved authentication route omits `configured`; it does not pretend
that the route is absent.

The `anthropic`/`oauth` entry is the Claude subscription. It runs only
through Claude Code, so the entry carries `route: "claude_code"` and is filled
from that route, never from the vault; a Claude login stored by an earlier
release is not read. `claude_code` holds the route's `installed`, `enabled`
and `signed_in`, and is omitted when the runtime has no Claude Code route:

| Claude Code route | `configured` | `state` | Check |
| --- | --- | --- | --- |
| Absent or off | `false` | `not_configured` | No effect of its own |
| On, not installed or not signed in | `false` | `reauth_required` | `error`, `auth_action_required` |
| On and signed in | `true` | `unverified` | No warning; the sign-in is Claude Code's own report |

The entry list still names the four provider/mode pairs, which clients check. Credential values, account identifiers, binding
identifiers, active work counts, login URLs, process arguments, skill content,
raw filesystem errors and configured browser paths are excluded.

## Status and failure meaning

- `ok`: the stated local observation succeeded. It is not a provider call,
  browser rendering test, language-server query or general readiness guarantee.
- `warning`: the selected feature needs attention or has limited evidence.
  Examples include unverified authentication, expired OAuth without an attempted
  refresh, unavailable skill descriptors and missing browser configuration.
- `error`: the requested observation failed, authentication requires action,
  or recovery holds execution in the selected workspace.
- `not_checked`: the feature was not selected, the caller lacks its additional
  permission, its manager is unavailable, or no language server has been
  explicitly started.

An unused missing tool does not fail baseline diagnostics. An absent alternative
authentication route does not invalidate a configured route. Only successful
refresh metadata supplies an authentication verification timestamp; even that
proves token-endpoint acceptance, not model access or billing.

HTTP 200 means a diagnostic report was produced, including any `error` checks.
Malformed workspace/query syntax returns HTTP 400 with `code: invalid_scope`;
unsupported feature selections return HTTP 400 with
`code: feature_unavailable`. Existing 401/403 capability behavior remains in
force. Raw rejected input is not reflected.

## Effect boundary

The endpoint never calls a model, loads a credential, logs in, refreshes,
starts a tool (the `auth` check only asks the Claude Code executable for its
version and sign-in state, as `biv-core claude-code status` does), installs a dependency, prepares another service, repairs files,
replays a request or changes permission grants. Authentication uses
`access.Manager.Inspect`, because the existing administrative `Status` method
may persist recovery state on presence drift. Inspect reports drift without
initializing a binding or changing recorded state.

Browser configuration reads are bounded to a regular, non-symlink JSON file of
at most 16 KiB. FIFOs and malformed/oversized files fail without starting a
process. The executable is only statted. Logged-in profiles, leases and website
state are not inspected.

This service endpoint cannot answer while the service is absent. A client
combines its own local diagnostics with this report and must retain unavailable
server observations as `not_checked`. Diagnostic output does not authorize a
repair. All remediation remains an explicit subsequent operation.

## Reference

The per-check structure and withholding of raw failure details were reviewed
against Kubernetes apiserver's `healthz/healthz.go`:
<https://github.com/kubernetes/apiserver/blob/master/pkg/server/healthz/healthz.go>.
Biv Core does not import that implementation. Unlike an excluded health check
reported as successful, an unselected diagnostic here is explicitly
`not_checked`; probes cannot invoke arbitrary maintenance callbacks.
