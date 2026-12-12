# Existing-model capabilities and limits

This increment inspects the already supported OpenAI and Anthropic routes.
It does not add providers, select a different model or widen permissions.

```sh
biv-core models inspect --provider anthropic --auth oauth --model "$MODEL"
biv-core run --provider anthropic --auth oauth --model "$MODEL" \
  --workspace "$PWD" --model-limits --context-margin-tokens 1024 \
  --prompt 'Read go.mod and report its module.'
```

`GET /v1/models?provider=...&auth=...&model=...` requires an explicit selection.
The result binds `provider`, `auth`, `requested_model`, returned `model` and
`source`. Nullable context/output limits stay unknown when absent. `capabilities`
retains provider-owned support details and `native` retains the original JSON
response, including unknown fields. For the OpenAI subscription route that is the
provider's envelope with only the selected model's entry left in `models`; the
catalog itself (`GET /v1/models` without a model) keeps every entry. Provider capability metadata is not
proof of account entitlement or a promise that Biv Core implements that tool.

| Route | Metadata contract | Interpretation |
| --- | --- | --- |
| OpenAI API key | `/v1/models/{model}` | Identity, not a reported context/output capacity |
| OpenAI OAuth | `/backend-api/codex/models?client_version=99.99.99` | Exact selected slug, reported default/maximum windows; no guessed missing fields |
| Claude API key/OAuth | `/v1/models/{model}` | `max_input_tokens`, `max_tokens`, lifecycle and raw capabilities |

The subscription query sends client version `99.99.99` so the endpoint returns
the complete list; it is not a claim to be a released client. Before
2026-11-11 Biv Core sent `0.0.0`, which returned an incomplete list. A missing selected slug fails
explicitly. No fuzzy selection or alternative account is attempted.

## Optional automatic budget

`--model-limits` / `model_limits: true` fetches metadata once before execution
and persists a `model_info` event. It uses a reported context window only when
the caller has not supplied one. A missing window requires an explicit
`--context-window-tokens`; it is never guessed from the model name or copied
from another auth route. Without `model_limits` a run still folds tool results
and estimates fit by the model's window, looked up at most once per route and
model per process, with none of these rules
([context management](context-management.md#the-models-window)).

The output request must fit a reported output maximum. An explicit context
override must fit the reported maximum when known. A reported effective-input
percentage adds sufficient headroom without reducing a caller's larger margin.
Unknown percentages are not replaced with a reference client's local default.
Retired Claude models fail rather than switching model IDs.

The existing preflight path still reserves `max_tokens` and the additional
margin, includes current tools/input, and recounts after compaction. Claude's
reported input window is used conservatively as the total guard ceiling with
output reserved inside it.

`max_tokens: 0` resolves to the reported output maximum (for example 128,000)
even without `--model-limits`; that inspection applies no context or lifecycle
rule. Without a reported maximum, Claude runs fail and GPT runs send no output
limit. Explicit values stay at most 1,048,576.

GPT OAuth metadata does not supply an input-token counting service. Consequently
`--model-limits` cannot turn that route into verified preflight: it still rejects
the unavailable counting capability. Its metadata remains useful for inspection
and explicitly chosen legacy compaction thresholds. Omitting `--model-limits`
preserves existing requests.


Run `6FVRPQ3QXLFUZ6PBJ5GVTWWLKD` also used `--model-limits` with Claude API-key
generation. It resolved the reported 1,000,000 window, reserved output 256 and
margin 1,024, recorded input budget 998,720 and provider estimate 1,566, then
completed with `MODEL-LIMITS-OK` and exit 0.

## Primary sources

- https://developers.openai.com/api/reference/resources/models/methods/retrieve
- https://platform.claude.com/docs/en/api/models/retrieve
