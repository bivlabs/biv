# Bounded recovery and OAuth refresh

`run --retries N` / `max_retries` accepts 0..5. Omitted/0 retains the previous
single-attempt behavior. This is a per-generation retry allowance, not extra
model/tool turns, a new deadline, or permission to repeat workspace effects.

Only an unsuccessful generation with no visible output can retry, on the same
provider/model/auth route. Fixed error codes and `Retry-After` distinguish
temporary rate limits/overload from quota and spend-cap failures. Unknown 429s
without a qualifying code/header are not assumed temporary. An incomplete
stream retries: a transport failure, a stream that ends early, an Anthropic
stream event out of shape or order (`invalid Anthropic response`), or a response
that sends no bytes for five minutes (`StreamIdleTimeout`; a response must also
start within five minutes) or only keep-alives (SSE comments, event names,
pings) for fifteen minutes (`StreamKeepAliveTimeout`). After such a stall, the
retry's response must send bytes within 30 seconds (`StreamRetryStartLimit`).
On the Claude Code route, which applies its own request timeouts and retries, a
run whose Claude Code sends no event and asks for no tool for fifteen minutes
is stopped as a stalled stream. Unknown errors, partial visible output, invalid
input, permission and billing failures stop explicitly.

The provider's valid `Retry-After` is honored up to one minute; a longer
requested wait stops the run instead of waiting. Otherwise the delay starts at
two seconds and doubles each attempt, with jitter, never above one minute. A
delay exceeding the remaining run deadline stops instead of retrying too early. Cancellation interrupts backoff. Adapters do not
nest their own retry loops. Counting, compaction and token-exchange requests are
not automatically repeated by this generation policy.

`model_request` and `model_metrics` include the attempt number. Every unsuccessful
generation has a `model_recovery` decision with category, action, HTTP status
when known, and any delay. Reported usage from a failed attempt is retained
separately with `purpose: "failed_attempt"`; missing usage is not fabricated.
Credential values and unknown error-code strings are not exposed; an unknown
code is recorded only as its SHA-256 prefix and length. Error bodies are not
kept, with one exception: the owner-only diagnostic record below.

## Failure reasons (`runtime.failure-reasons.v1`)

`category` keeps its meaning. Each `model_recovery` decision also names what
happened (`failure_reason`) and what the engine did (`failure_action`):

| Reason | Basis | Default action |
| --- | --- | --- |
| `rate_limit_short` | 429 with `Retry-After` of a minute or less, or `rate_limit_exceeded`/`slow_down` | `wait_retry` |
| `plan_window_used` | `usage_limit_reached`, or Claude Code's plan-limit refusal | `stop_owner` |
| `spend_cap` | `insufficient_quota`, `billing_*`, HTTP 402 | `stop_owner` |
| `overloaded` | 529, `server_is_overloaded`, `overloaded_error` | `wait_retry` |
| `rate_limit_unknown` | any other 429 | `stop_owner`; a `Retry-After` over a minute is `wait_retry`, outcome `exhausted` |
| `auth_expired` | OAuth 401 the engine may still refresh | `refresh` |
| `auth_revoked` | 401 after a refresh or with no refresh possible, missing credential, Claude Code signed out | `stop_owner` |
| `model_entitlement` | 403, a 404 naming the model by code or message (Claude Code included), a 400 with `model_not_found` (the ChatGPT route), a 400 with `claude_code_version_too_old` (a Claude Code below what the model or the organization requires), `usage_not_included`, a model absent from the subscription catalog | `stop_owner`; except for a 403, the run error says the model is not available on this account and to pick another with `/model`. For an older Claude Code it says to update that instead, and `failure.reason` is the code |
| `context_overflow` | `context_length_exceeded`, the core's context limit | `compact`; one overflow summary when native compaction still exceeds the budget |
| `provider_state_rejected` | refused encrypted content or thinking signature, or a 400 naming a thinking block of the sent history (`messages.N`) other than a missing one | `drop_state` |
| `image_rejected` | `unsupported_content_type`, documented image codes | `stop_owner` |
| `policy_refusal` | `invalid_prompt`, documented content-policy codes | `stop_owner` |
| `bad_request` | other 400, 404, 409, 413, 422; invalid input; output limit | `stop_owner` |
| `stream_cut` | transport failure or a stream that ended early | `retry` |
| `stream_stall` | idle or keep-alive-only limits, Claude Code silence | `retry` |
| `server_error` | 500 `api_error`, other 5xx | `wait_retry` |
| `route_process_failed` | Claude Code failed to start, exited without a result or reported an error subtype | `stop_owner` |
| `unknown` | none of the above | `stop_owner` |

Actions are `retry`, `wait_retry`, `wait_reset`, `refresh`, `compact`,
`drop_state`, `switch_route` and `stop_owner`. They describe the existing
behavior: `retry` and `wait_retry` are the same-route resend above (wait_retry
for a provider-side limit), `drop_state` is the provider-state drop. The engine
applies `wait_reset` (a goal waiting for a plan reset) and `switch_route` (a
model slot choosing its fallback at the switch line) only when it admits work,
never after a failed call, so no failure record carries them yet; a slot never
moves to another account or an API key. `outcome` is `stopped` when the
decision ended the call, `exhausted` when a recovery was due but the retry
allowance, the one-minute wait limit or the deadline ran out, and empty while
the engine continues; the next successful call's `model_metrics.recovered`
then settles the open failures as `recovered`. A cancellation or a run deadline
has no reason.

When native compaction still exceeds the byte or token budget, the core makes
one stronger pass: the model, with no tools, writes a text summary of the same
history, which unlike a native summary keeps no message verbatim (as the
[handoff summary](context-management.md#handoff-summary) does; `context_compacted`
reason `overflow_summary`). It is recorded as one `model_recovery` with
`category` and `failure_reason` `context_overflow` and `failure_action`
`compact`, no HTTP status: `action` `compact` and no outcome when the summary
fits, `stop` with `outcome: exhausted` when the summary call fails or the
result still does not fit, and the run then fails with `context_limit`. No
second pass follows. Without a known window (no automatic threshold and no
`context_window_tokens`) the pass cannot size its calls and the native error
stands.

The same decision records `route` (provider, auth, model, `account` as the
auth binding digest, slot), `phase` (`before_first_byte`, `mid_stream`,
`tool_wait` while Claude Code waits on the core's tools, `process_start`),
`provider_code`, `retry_after_ms`, `reset_at`, `quota_used_pct` (the route's
most-used plan window as last reported), `provider_request_id`, `elapsed_ms`,
`bytes_before_fail` and `diagnostic_ref`. A failed run's `failure` repeats
`failure_reason`, `failure_action` and `outcome`.

## Owner-only diagnostic bodies (`runtime.diagnostic-bodies.v1`)

Only when the reason is `rate_limit_unknown`, `bad_request`, `unknown` or
`route_process_failed`, the core keeps the provider's response body (Claude
Code's result line) in `DATA_DIR/diagnostics` (directory 0700, files 0600) and
names it in `diagnostic_ref`. Before anything is written, the body is masked:
any stretch of 32 bytes or more (or a whole message of 12 or more) that
repeats the request's system text, messages or tool arguments, also in JSON
escaped forms, is replaced by `[prompt echo]`; bearer, cookie, token, key,
secret, password, JWT, provider-key and email shapes and long opaque tokens
are replaced; and at most 4 KiB is kept. Records older than 30 days are
removed. A body never enters model input, run events, a screen or public
records. Reading one needs operator authority:

```sh
biv-core diagnostics body ID
```

## Daily failure summary (`runtime.failure-summary.v1`)

`GET /v1/diagnostics/failures/summary?day=YYYY-MM-DD` (`biv-core diagnostics
failures [DAY]`) reads one local day from the retained journals, without
contacting providers; see the [core contract](core-contract.md).

For an OAuth HTTP 401, the core may refresh once within the same retry allowance.
The credential owner serializes load/refresh/save and compares the rejected
access token. If another request already rotated it, the newer record wins
without using the old refresh token again. API keys never trigger OAuth or an
alternate credential route.

Operators can explicitly refresh an existing OAuth record:

```sh
biv-core auth refresh --provider openai
```

The Claude subscription has no stored OAuth record to refresh: Claude Code keeps
its login, and a refresh for `anthropic` is refused with 409 `own_login_route`.

This calls `POST /v1/auth/{provider}/refresh`. The response contains only
provider, OAuth mode, `refreshed` and nullable expiry. It does not return tokens,
log in through a browser, forge expiry or select another profile.

## Local evidence

Race/shuffle tests passed for core, both provider adapters, access and CLI.
The checks include a real command that appends once before a model retry,
partial-output/budget/unknown-error rejection, idle and incomplete stream retry,
a Retry-After above a minute stopping, concurrent expiry and rejected
token refresh sharing one rotation, and both real Unix-socket CLI OAuth paths
refreshing once before generation succeeds on the same auth route. These are
isolated fixture credentials, not live account evidence.

## Primary contracts and reference differences

- OpenAI rate/error classification and Retry-After:
  https://developers.openai.com/api/docs/guides/rate-limits
  https://developers.openai.com/api/docs/guides/error-codes
- Claude HTTP/stream errors, rate limits and spend-cap 429s:
  https://platform.claude.com/docs/en/api/errors
  https://platform.claude.com/docs/en/api/rate-limits

Unlike reference failover systems, Biv Core does not rotate accounts, and it
changes models only through a slot's agreed plan-limit lines at admission. A
plan-limit 429 inside a running slot run stops it; any plan status the refusal
reported steers the next admission.
The existing unknown-tool-outcome recovery still requires inspection rather than
automatic side-effect replay.
