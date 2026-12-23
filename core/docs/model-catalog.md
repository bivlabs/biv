# Fresh model catalogs

The `runtime.models-catalog.v1` capability advertises:

`GET /v1/models/catalog?provider=openai|anthropic&auth=oauth|api-key`

Both parameters are required. This route requires the same `read` grant as
`GET /v1/models`. It grants neither submission nor API-key billing authority.
Each call resolves the selected credential through the core and performs a fresh
native lookup. There is no disk cache, implicit provider/auth selection, or
fallback to another account. The core holds the account binding and one
`model_catalog` scheduler admission until the complete lookup returns, including
all pagination. Provider backoff applies to the same bound route. Request
cancellation or client revocation cancels the native request.

The JSON response is:

```json
{
  "provider": "openai",
  "auth": "oauth",
  "source": "openai.codex.models",
  "models": [],
  "native": {"models": []},
  "roster": []
}
```

`models` is always an array, including when the provider advertises no entries.
`roster` is the queried provider's [model roster](#model-roster), an empty array
when none is configured. It is read before the native lookup and is the same for
both auth routes of a provider.
Each entry uses the existing `ModelInfo` shape: `provider`, `auth`,
`requested_model`, `model`, `source`, `native`, reported capacity fields,
`counting`, `lifecycle`, `capabilities`, `reasoning_efforts`, and `thinking_types`.
For catalog entries, `requested_model` equals the provider-advertised identity.
Capacity fields remain null when unknown. No identity or capability is inferred
from a model name.

The following additive fields are available on catalog entries and existing
`GET /v1/models?provider=...&auth=...&model=...` inspection results:

| Field | JSON type | Meaning |
| --- | --- | --- |
| `display_name` | string, optional | Provider display label |
| `description` | string, optional | Provider description |
| `default_reasoning_effort` | string, optional | Provider-advertised default |
| `priority` | integer, optional | Provider ordering value; zero differs from absent |
| `visibility` | string, optional | Provider visibility; an entry marked `hide` remains in the catalog |

`reasoning_efforts: null` and `thinking_types: null` mean unknown.
An empty array means known to have no advertised choices. Clients use these
normalized fields, not vendor-specific JSON, for their model and effort pickers.
Clients may filter `visibility: "hide"` and record their local observation time;
this version does not emit `observed_at`. Metadata is an observation, not a
promise of account entitlement or of a subsequent generation succeeding.

## Native provenance and limits

- OpenAI OAuth uses the ChatGPT subscription models endpoint with the account header and the
  engine's own `originator: biv-core` header. Source is `openai.codex.models`. Slug, label, description, default
  reasoning level, supported levels, priority, visibility, and context capacity
  are normalized. Catalog `native` retains the complete response, while each
  entry retains its original record. Existing inspection retains its original
  complete provider envelope in `native`.
- OpenAI API-key uses public `GET /v1/models`. Source is `openai.models.list`.
  It reports identities only; effort and capacity remain unknown. Catalog
  `native` retains the envelope and entry `native` retains the original record.
  Existing public inspection keeps source `openai.models.retrieve`.
- Anthropic uses `GET /v1/models` under the selected auth mode and follows
  `has_more` with `last_id` as `after_id`. Source is `anthropic.models.list`.
  Advertised capability choices use the same interpretation as inspection;
  the core does not retrieve every listed model individually. Catalog `native`
  is an array of original page objects, including for a one-page response.
  Each entry retains its original record. Existing inspection keeps source
  `anthropic.models.retrieve`.

Unknown native fields survive normalization. Malformed or cross-route responses,
duplicate identities, inconsistent cursors, and non-progressing pagination fail
the complete lookup rather than return a partial catalog. Each response is
bounded at 4 MiB; Anthropic additionally bounds the sum of page response bytes
at 4 MiB. An oversized observation fails without claiming completeness.

## Model roster

The `runtime.models-roster.v1` capability adds an operator-managed, ordered list
of model IDs per provider. It is curation for client pickers. It does not grant
models, hide them from the catalog, or change submission; the live catalog
validates which roster entries the account currently advertises.

`GET /v1/models/roster` requires `read` (the operator also qualifies).
`PUT /v1/models/roster` requires `operator` and replaces the whole document.
Repeating the same body is idempotent and leaves the stored file untouched.
Both return the current document:

```json
{"version": 1, "providers": {"openai": ["gpt-6.2-sol"], "anthropic": []}}
```

`version` must be 1 and `providers` an object. Keys are limited to `openai` and
`anthropic`; an omitted key or `null` stores an empty list, and responses always
contain both keys. Each provider holds at most 32 IDs, each 1-256 bytes of UTF-8
without whitespace or control characters, with no duplicates. Unknown fields,
unknown providers and invalid lists fail with 400 and change nothing.

The document lives in `models-roster/state.json` under the data directory and
is published by write, fsync and rename under a directory lock, so it survives
restart. A `models-roster.initialized` marker distinguishes first setup from a
lost directory: a missing or unreadable state after setup fails with 503 rather
than being recreated empty.

```sh
biv-core models roster list
biv-core models roster add openai gpt-6.2-sol
biv-core models roster remove openai gpt-6.2-sol
```

`add` appends an absent ID and keeps an existing one in place; `remove` deletes
it if present. Both read the document and `PUT` the whole result through the
HTTP API, so concurrent operator edits are last-writer-wins. Each prints the
resulting document.

## Pinned default

The `runtime.models-default.v1` capability stores one route and effort that a
client may start new work with: `{provider, auth, model, effort}`. It is a
preference for client pickers. It grants nothing and changes no submission, and
it is not checked against the catalog, the roster or the model's supported
efforts, so it stays when the account stops advertising the model.

`GET /v1/models/default` requires `read`. `PUT /v1/models/default` and
`DELETE /v1/models/default` require `control` and an owner-scope registration
(workspaces exactly `["/"]`, not goal-bound); the operator also qualifies. All
three return the current value:

```json
{"default": {"provider": "anthropic", "auth": "oauth", "model": "claude-sonnet-5-6", "effort": "medium"}}
```

`{"default": null}` means nothing is pinned. `provider` is `openai` or
`anthropic`; `model` is 1-256 bytes of UTF-8 without whitespace or control
characters; `effort` is optional, at most 64 characters of `a-z`, `0-9`, `-`
and `_`. `auth` must be `oauth`: only a subscription route may be chosen
without the owner asking, so an API-key route fails with 400 and
`code: "subscription_route_required"`. Other invalid values and unknown fields
fail with 400 without a code. A refused request changes nothing, and repeating
the same PUT leaves the stored file untouched.

The value lives in `models-roster/default.json`, published like the roster
under the same directory lock. A missing file means nothing is pinned; an
unreadable or invalid file fails with 503 and is never overwritten. A core
without this capability ignores the file.

```sh
biv-core models default
biv-core models default set anthropic claude-sonnet-5-6 medium
biv-core models default clear
```

## Model slots

The `runtime.model-slots.v1` capability keeps named model places that an
application fills and the engine resolves. Biv names them after its roles
(`plan`, `work`); the engine knows only the names.

`GET /v1/models/slots` requires `read`. `PUT /v1/models/slots` replaces the
whole set and requires what `PUT /v1/models/default` requires. Both return the
current set:

```json
{"slots": [{"name": "work",
  "primary": {"provider": "openai", "auth": "oauth", "model": "gpt-6.2-sol", "effort": "xhigh"},
  "fallback": {"provider": "anthropic", "auth": "oauth", "model": "claude-sonnet-5-6", "effort": "xhigh"},
  "switch_at_percent": 20, "stop_at_percent": 3}]}
```

`biv-core models slots` prints the set; `biv-core models slots set`
replaces it with the same JSON document read from standard input.

There are at most 16 slots. A name is 1-32 bytes of `a-z`, `0-9`, `-` and `_`,
starting with a letter. Each route follows the pinned-default rules, so only a
subscription route is allowed (`subscription_route_required` otherwise). The
optional fallback names another provider; another model or account of the same
provider is not a fallback. `0 <= stop_at_percent <= switch_at_percent <= 100`.

A run request names a slot with `model_slot` and leaves `provider`, `auth`,
`model`, `reasoning` and `auth_binding_id` empty. Admission resolves it from
the plan status each route last reported (`GET /v1/quota`): the most-used
window of that route's latest status that limits the route's model, a window
past its reset counting as unused. A window Claude Code names after a model
family (`seven_day_fable`, `seven_day_opus`) limits only models whose ID names
that family; every other window limits every model of the route. A response
names only the windows that bound it, so a window an earlier report of the
account named and the latest did not (the family windows a `/usage` query
reads) still counts, as last read, until it resets; the published quota status
shows each report as it came.

- The primary is used unless a line below applies. An unknown status never
  causes a switch.
- With `switch_at_percent` or less left on the primary and more left on the
  fallback, the fallback is used (`primary_low`).
- A route with `stop_at_percent` or less left is not used. The fallback takes
  over if it is above that line or unknown (`primary_stopped`); otherwise the
  request fails with 409 and `code: "plan_limit_stop"`, naming the earliest
  reset.

With `runtime.model-slot-availability.v1` a route without a usable sign-in is
dropped before those lines apply:

- A ChatGPT sign-in (`openai`/`oauth`) is usable while the runtime keeps it and
  it does not have to be signed in again; an expired token that can still be
  refreshed counts. Otherwise the route's reason is `not_signed_in`,
  `reauth_required` or `recovery_required`.
- The Claude Code route (`anthropic`/`oauth`) is usable while it is on, its
  executable is there and Claude Code reports a signed-in account in the
  runtime's folder; otherwise the reason is `claude_code_route_off`,
  `claude_code_not_installed` or `claude_code_signed_out`.
- A primary without one yields to a fallback with one (`primary_unavailable`),
  and the lines above then apply to the fallback alone. A fallback without one
  is never switched to, as if the slot had none.
- With neither, the request fails with 409 and `code: "slot_unavailable"`;
  `slot_unavailable` names the slot, each route (`role`, `provider`, `auth`,
  `model`, `reason`) and `checked_at`, when admission last checked them.

Admission learns this without a network call and outside its lock. It keeps a
usable answer for 30 seconds and checks an unusable one again at the next
admission at least 5 seconds later; turning the Claude Code route on or off
counts from the next admission. A run's own route is not checked: it fails at
its first model call, as before.

A child task names a slot the same way: a goal run's child one of the goal's
`model_slots`, and, with `runtime.run-task-slots.v1`, an ordinary run's child
one its parent's `task_model_slots` lists ([delegation](delegation.md)).

The admitted request records the chosen route and effort and `model_choice`:
`{slot, candidate, reason, primary_left_percent, fallback_left_percent}`, with
`candidate` `primary` or `fallback` and `reason` `primary`, `primary_low`,
`primary_stopped` or `primary_unavailable`. A [subscription-only assignment](delegation.md#subscription-only-task-selection)
records `task_fable` when it uses the protected model. Its primary and fallback
percentages refer to that model and the selected alternative. A recorded choice
never authorizes another protected call. A slot run may change its session's route, as with
`allow_route_change`. A retry with the same request ID returns the first run,
whatever the plans say by then. A follow-up queue entry may name a slot; the
queue resolves it when it admits the entry. A slot never moves to an API key or
to another account.
