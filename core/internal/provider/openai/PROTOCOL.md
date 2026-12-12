# OpenAI protocol boundary

Verified on 2026-11-05 against official OpenAI documentation and the official
subscription client's public source.
The implementation is independent and uses only the Go standard library.

## Sources

- Responses request, input/output items, streaming and usage:
  https://developers.openai.com/api/reference/resources/responses/methods/create
- Streaming event reference:
  https://developers.openai.com/api/reference/resources/responses/streaming-events

## Integration contract

`New(*http.Client) *Client` implements `provider.Backend`. Nil uses the shared
HTTP defaults. A supplied client's transport/timeout are retained, but redirects
are disabled on a private client copy. There are no endpoint overrides, retries,
credential-file reads, implicit refreshes or billing-mode fallbacks.

API keys exclusively use `https://api.openai.com/v1/responses`. OAuth exclusively
uses `https://chatgpt.com/backend-api/codex/responses` with bearer access token and
`ChatGPT-Account-Id`. Both stream and set `store:false`. API-key requests honor
`Input.MaxTokens`; OAuth omits `max_output_tokens`, which is absent from the
subscription request contract. **The shared MaxTokens field is therefore not a
hard generation cap for OAuth.** Core must not promise that cap in this mode.
Instructions are supplied explicitly, including an empty string when absent.
Tools explicitly set `strict:false` to preserve caller schemas without imposing
strict-schema required-property constraints.

`BeginOAuth("")` uses `http://localhost:1455/auth/callback`; the explicit
`http://127.0.0.1:1455/auth/callback` spelling is also accepted. The official
subscription client uses the latter and also supports port 1457; Biv Core intentionally uses
only the parent's specified port 1455. Authorization requests use the public
client `app_EMoamEEZ73f0CkXaXp7hrann`, S256 PKCE and random state. Scopes are
`openid profile email offline_access`; connector scopes the official client
requests are omitted because this adapter does not access connectors.

CLI owns callback reception, validates the returned state against `Login.State`,
rejects provider callback errors, and passes only the authorization code to
`ExchangeOAuth`. The backend checks that the in-memory Login URL still binds its
verifier, state and redirect; this does not replace validation of received state.
Login must be single-use and discarded by CLI after success/cancellation.
Exchange and refresh POST to `https://auth.openai.com/oauth/token`; exchange uses
form encoding, refresh uses JSON, neither uses a client secret.

Account metadata comes from the ID-token auth claim, then the access-token auth
claim. JWT payload decoding is not signature verification or local authorization.
OpenAI validates the bearer token. Refresh preserves the old refresh token and
account if omitted, accepts rotation, and rejects account changes. Expiration
comes from `expires_in` or the access JWT `exp`. FedRAMP is deliberately rejected
rather than sending those credentials to the public ChatGPT endpoint.

Only `response.completed` with completed status is success. EOF, `[DONE]`,
incomplete/cancelled status and provider errors fail. Final output snapshots and
item-done events reconcile incremental text and function arguments; incomplete,
conflicting or duplicated calls never become executable calls. Calls are returned
only after whole-response completion. Usage distinguishes absent from zero.
HTTP, token-decode and provider-stream errors do not expose response bodies.
Caller callback errors are preserved. Context cancellation closes the HTTP body.

Cache reuse sends the core's session-stable `prompt_cache_key`. On the
subscription route it also supplies that opaque affinity value as `Session-Id`;
the official client identifies this header as ChatGPT's cache-affinity source.
API-key requests do not receive this subscription header. Provider-default
omits both Biv Core cache hints. No model-specific breakpoint, retention or
prewarm field is inferred.
Usage preserves the old total input counter and adds nullable normalized counts.
`cached_tokens` and `cache_write_tokens` are disjoint parts of input; ordinary
input is derived only when both are reported. Missing writes are not guessed
as zero.

## Deliberate limits

Local wire tests establish protocol behavior independently of account access.
Subscription endpoints are evidenced by the official client's source, not a stable
public third-party API guarantee.

Turn/Message retain completed native output items in provider-tagged state.
Requests include encrypted reasoning; subsequent tool turns replay the complete
native output, including reasoning and assistant phase values, before tool
results. The core persists but does not interpret these opaque fields.

## Native compaction

`Compact` has auth-specific transports. API keys use the standalone
`/v1/responses/compact` JSON endpoint and preserve its entire canonical output.
OAuth uses streaming `/backend-api/codex/responses` with the `compaction`
request kind, `responses_compaction_v2` implementation and `memento` strategy
in the turn metadata (`x-codex-turn-metadata`). The subscription standalone path returned 404 during
verification and is not used. No retry changes billing mode.
The request ends with `{"type":"compaction_trigger"}`; metadata alone does not
invoke compaction. The control item is not retained in the next context.

OAuth compaction accepts exactly one encrypted checkpoint, preserves its unknown
native fields and retains source user messages verbatim before it. It does not
silently truncate user input to the official client's token constants. Compaction output
is accepted by the stream parser only for a compaction request; an ordinary reply
or tool call cannot substitute for a checkpoint. Neither compact transport accepts
Biv Core's summary output limit. See `docs/context-management.md` for the
journal boundaries and restart contract.

## Preflight counting

Added on 2026-11-06. `TokenCounter` supports API keys only. It reuses generation
serialization for the model, instructions, tools and canonical full input,
including opaque native items and current tool results. It sends
`POST /v1/responses/input_tokens` with `truncation: "disabled"`, excluding
stream/output-limit/cache generation controls. A response must identify itself
as `response.input_tokens` and contain nonnegative integer `input_tokens`.
Missing/null/invalid counts fail rather than becoming zero. Results carry
`kind: "provider_count"` and `source: "openai.responses.input_tokens"`.

There is no verified ChatGPT subscription counting route. OAuth is rejected
before network access; the adapter never substitutes API-key authentication,
another model or a local character estimate. Existing OAuth generation and
compaction do not require this optional capability.

Primary counting contracts:
https://developers.openai.com/api/docs/guides/token-counting
https://developers.openai.com/api/reference/resources/responses/subresources/input_tokens/methods/count

## Subscription cache affinity

The 2026-11-06 correction follows the `Session-Id` header the official client
sends, not a guessed underscore-named header.

The cache key is validated before becoming an OAuth header. The wire fixture
covers reuse/default policies on both auth routes and rejects header injection.
A conforming affinity hint alone is not evidence of a live cache hit.
