# Direct Anthropic protocol

Inspected on 2026-11-05. Standard library implementation; no SDK, reference
runtime, CLI subprocess, credential-file discovery, API-key generation,
account selection, retries, or billing-mode fallback.

## Integration

- `New(client *http.Client) *Client` implements `provider.Backend`. Nil selects
  `provider.NewHTTPClient()`. A supplied transport/timeout is retained; a private
  client copy disables redirects to prevent forwarding credentials.
- The adapter takes API keys only, sent as `x-api-key` to
  `https://api.anthropic.com/v1/messages`. It sends no `Authorization` header,
  no Claude Code identity line, User-Agent, `x-app` header or Claude Code/OAuth
  beta; the only beta it sends is the compaction beta below.
- The Claude subscription (`oauth`) is not served here. Since 2026-11-21 it
  runs only through the owner's own Claude Code (package `claudecode`, see
  docs/core-contract.md): Anthropic's terms
  (https://code.claude.com/docs/en/legal-and-compliance) allow Claude Free,
  Pro and Max sign-in only in Claude Code and Claude.ai. Every entry point
  given an OAuth credential, and `BeginOAuth`, `ExchangeOAuth` and
  `RefreshOAuth`, return `provider.ErrClaudeCodeRouteOff` before any request;
  `OAuthOff` gives the core the same refusal while the Claude Code route is off.
- Zero `MaxTokens` means 4096. Negative limits are rejected.
- The callback stops at `message_stop`, not TCP EOF. A complete message and
  closed blocks are required. Tool JSON fragments replace the initial object
  only after accumulation and must form a complete JSON object. Truncation,
  malformed events, callback errors, cancellation, and stream errors fail the
  turn; no partial tool calls are returned for execution.
- Usage fields are cumulative replacement counters. Omitted/null fields
  preserve earlier values, including cache counters; explicit zero replaces.
- Normalized total input is ordinary input plus cache reads plus cache writes,
  only when all three counters are known. The old flat input field stays ordinary
  input. Negative or overflowing counters fail the turn.
- Cache reuse sends top-level `cache_control: {"type":"ephemeral","ttl":"5m"}`
  for automatic conversation caching. Provider-default omits that field.
- `Compact` sends a non-streaming Messages request with `compaction.type`
  `summarize` and the `compact-2026-09-04` beta. It requires stop reason
  `compaction` and one signed block. Later requests replay that block unchanged,
  including unknown fields, and carry the same beta. Tool definitions and the
  system prompt remain those of the selected request.
- Compaction usage sums `usage.iterations`, not the zero top-level reply counts.
  Missing counters remain unknown. A missing/truncated summary fails and retains
  any reported usage without producing replacement context.
- Empty thinking text is serialized as `"thinking":""`, not omitted. Earlier
  Biv Core native blocks lacking that required field receive only the empty
  field in outbound JSON; signatures, unknown fields and original journal bytes
  are preserved. HTTP failures expose fixed native-state categories, never the
  raw error body.

## Preflight counting

Added on 2026-11-06. `CountTokens` sends the same model, system prompt, tools,
native messages and current tool results to
`/v1/messages/count_tokens`. Generation-only max-token, stream, top-level cache
and compaction controls are omitted. The API-key header is unchanged; native
compacted input keeps the compaction beta.
No model generation is performed by this method.

The official API describes this count as an estimate. Results retain
`kind: "provider_estimate"` and `source: "anthropic.messages.count_tokens"`;
nonnegative integer zero is valid, while missing/null/invalid counts fail.
HTTP errors are redacted through the existing safe error categories. Account
acceptance is a live-verification fact, not established by the local fixtures.

## Primary sources

- Official streaming lifecycle, partial tool input, usage and errors:
  https://platform.claude.com/docs/en/build-with-claude/streaming
- Official automatic caching and usage partition:
  https://platform.claude.com/docs/en/build-with-claude/prompt-caching
- Official input counting and estimation limits:
  https://platform.claude.com/docs/en/build-with-claude/token-counting
  https://platform.claude.com/docs/en/api/messages/count_tokens
- On-demand compaction and preserved thinking:
  https://platform.claude.com/docs/en/build-with-claude/compaction-on-demand
  https://platform.claude.com/docs/en/build-with-claude/compaction-thinking-blocks
- Official SDK request version and Messages definitions:
  https://github.com/anthropics/anthropic-sdk-typescript/blob/main/src/client.ts
  https://github.com/anthropics/anthropic-sdk-typescript/blob/main/src/resources/messages/messages.ts
  https://github.com/anthropics/anthropic-sdk-typescript/blob/main/src/resources/beta/messages/messages.ts
- Claude subscription sign-in is limited to Claude Code and Claude.ai:
  https://code.claude.com/docs/en/legal-and-compliance

## Validation boundary

HTTP fixtures exercise actual request serialization, stream assembly, error
redaction, redirect refusal and cancellation through the supplied client
transport, and every fixture request is checked for the absence of any Claude
Code identity, User-Agent, app header, bearer token or OAuth beta. Those
fixtures do not access real credentials.

The shared contract retains provider-native assistant blocks, including thinking
signatures and redacted-thinking data, for subsequent tool turns. Server tools,
images and automatic continuation of `pause_turn` remain outside this increment;
unsupported blocks fail rather than being silently dropped. `max_tokens` and
context exhaustion fail as incomplete turns.
