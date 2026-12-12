# Explicit model inputs

The image and reasoning contracts. Verification uses local fixtures and does not claim live-account acceptance.

## Images

Biv Core owns immutable image bytes. The client uploads explicitly selected
local files; it does not ask the core to read an arbitrary client path.
Requests, drafts and conversation messages carry content hashes and checked
metadata. The core resolves those references before provider generation,
counting or compaction. A missing or changed object is an error.

The initial product policy accepts PNG and JPEG, up to 6 MiB each, eight
images and 16 MiB in the active context, at most 8000 pixels on either side
and 20 million pixels. These are Biv Core limits, not claims about a vendor's
maximum. Unsupported formats are rejected rather than silently converted.
Original bytes remain unchanged.

Both OpenAI authentication paths use Responses input messages. Image content
uses `type: input_image` with an explicit data URL. Anthropic Messages uses an
image block with a base64 source, MIME type and data. Existing API-key/OAuth
endpoints and headers remain responsible for authentication.

Removing an attachment removes the reference from the next submission.
It does not delete bytes needed by an older request or fork. Draft text and
attachments share a revision and idempotent save receipt. A retry sends the
same references, image bytes and settings; a later edit cannot change it.

The implemented storage endpoints are `POST /v1/images` with `{name,data}`
(base64 JSON bytes), and `GET /v1/images/{sha256}` with `{image,data}`.
Run requests and safe-boundary instructions accept `images` references.
Draft responses always include `images`; absence identifies an older response
whose image state is unknown. A draft change omitting `images` updates text
only, while an explicit empty list removes attachments. This keeps editor
completion and identical retries independent of later attachment edits.

Native subscription image output uses the same verified image references and
scoped store. See [subscription image generation](image-generation.md) for
its route/write gates, exclusive file publication, saved-result follow-up,
compaction and failure contract.

## Reasoning and support evidence

OpenAI's effort field is `reasoning.effort`. Supported values and defaults
vary by model. Anthropic's effort field is `output_config.effort`; its
thinking configuration is a separate field. Do not map effort to an invented
token budget or infer adaptive-thinking support from a model name.

The UI uses advertised model capabilities for automatic effort cycling.
Missing capabilities mean unverified support, not “off” or “supported.”
Explicit settings are validated against the selected transport's contract;
provider rejection is reported without changing the model or authentication.
No live-account acceptance is claimed from a local HTTP fixture.

Requests accept `reasoning: {effort, thinking, budget_tokens}`. An entirely empty
object is omitted from new serialized requests, preserving old idempotency.
OpenAI effort accepts a provider identifier of at most 64 lowercase letters,
digits, hyphens or underscores, including new advertised values. Anthropic
effort accepts `low`, `medium`, `high`, `xhigh` or `max`.

Anthropic thinking accepts `adaptive`, `enabled`, `disabled` or `between_tools`.
Only `enabled` accepts a budget, which must be at least 1024 and strictly below
the request's output limit. Effort never enables thinking implicitly. Native
Anthropic compaction uses its separately selected output limit; an incompatible
thinking budget is rejected rather than adjusted silently.

Model metadata exposes `reasoning_efforts` and `thinking_types`. Null means
unknown; an empty list means no advertised values. The subscription catalog's
`supported_reasoning_levels` and Anthropic's per-value `supported` fields are
the sources. Thinking-type acceptance is read independently of the overall
thinking capability: a model can accept `disabled` while not supporting thinking.
The public OpenAI model identity response leaves these choices unknown.

The existing native-state boundary already retains OpenAI reasoning items
and Anthropic thinking/signature/redacted blocks. The new controls must keep
those original JSON blocks, ordering and event cursors intact across tools,
retries, continuation and forks. Settings are recorded with the immutable
request and included in provider-request observations.

Biv exposes `/reasoning`, Ctrl+T effort cycling, and the `effort`/`thinking`
rows in `/options`. `/set thinking enabled 2048` sets an explicit budget;
`/unset thinking` restores the provider default. CLI submission uses `--effort`,
`--thinking` and `--thinking-budget`. Choices apply to the next run and are
cleared when a different model route is selected, including through a session
or fork. Recorded requests and pending submission snapshots are unchanged.
The client refuses a submit receipt that silently changes these settings.

## Source review

Reviewed on 2026-11-07:

- OpenAI vision guide: `https://developers.openai.com/api/docs/guides/images-vision`
- OpenAI reasoning guide: `https://developers.openai.com/api/docs/guides/reasoning`
- Responses reference: `https://developers.openai.com/api/reference/resources/responses/methods/create`
- Anthropic vision: `https://platform.claude.com/docs/en/build-with-claude/vision`
- Anthropic effort: `https://platform.claude.com/docs/en/build-with-claude/effort`
- Anthropic adaptive thinking: `https://platform.claude.com/docs/en/build-with-claude/adaptive-thinking`
- Anthropic SDK wire types: `https://github.com/anthropics/anthropic-sdk-typescript/blob/main/src/resources/messages/messages.ts`
- Anthropic model capabilities: `https://github.com/anthropics/anthropic-sdk-typescript/blob/main/src/resources/models.ts`

The source review used public documentation and existing code. It did not
read credentials, call authorization/token endpoints, invoke paid models or
install a reference SDK.

Current integration points are `provider.Input`, both provider request
builders, `core.loop`/`prepareContext`, immutable run admission, and the
revisioned draft store. The public OpenAI model lookup reports identity but
not a full capability matrix; the subscription catalog and Anthropic model
lookup retain their complete native metadata. That distinction must remain
visible instead of being filled with guessed values.
