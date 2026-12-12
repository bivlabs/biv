# Existing runtime controls through Biv

Biv submits client intent to Biv Core's v1 Unix-socket API. Execution,
provider calls, context management, child runs, memory and permission enforcement
remain in Biv Core. This increment connects its existing capabilities; it does
not add a visual TUI, PTY, model provider or second runtime.

## Opt-in submission fields

Both `run` and `plan` accept:

| CLI option | v1 field | Contract |
| --- | --- | --- |
| `--cache` | `cache` | `reuse` or `provider-default`; omitted keeps reuse |
| `--context-bytes` | `context_bytes` | 0 uses runtime default, otherwise 1,024..4,194,304 bytes |
| `--compact-at-tokens` | `compact_at_tokens` | 0 disables the soft trigger; maximum 1,073,741,824 |
| `--compact` | `compact` | Compact before continuation; requires `--session` |
| `--compaction-max-tokens` | `compaction_max_tokens` | 0 uses runtime default; at most 65,536, where supported |
| `--context-window-tokens` | `context_window_tokens` | Explicit selected-model window; positive enables preflight |
| `--context-margin-tokens` | `context_margin_tokens` | Additional margin; requires a window or `--model-limits` |
| `--retries` | `max_retries` | 0..3, default 2 (`protocol.DefaultMaxRetries`); Biv Core retries a transient failure on the same route before any output |
| `--model-limits` | `model_limits` | Resolve model metadata and verified limits |
| `--max-tasks` | `max_tasks` | Root descendant cap 1..16, paired with task-turns |
| `--task-turns` | `task_turns` | Root reserved descendant-turn pool 1..256 |
| `--memory` | `memory_scope` | `user`, `workspace`, `all` (default) or `off` |
| `--memory-mode` | `memory_mode` or session controls | `on`, `recall-only` or `off`; requires `runtime.memory-controls.v1` |
| `--allow-memory-write` | `allow_memory_write` | Never granted by default; build only, requires a memory scope |

The two context token fields are each at most 1,073,741,824. An explicit window
must exceed output limit plus margin. With the default `--max-tokens 0`, Biv Core
resolves the model's output maximum first and rechecks the window against it. Missing optional values remain omitted
on the wire, preserving the old request defaults and idempotency behavior.
Invalid local combinations fail before contacting the core.

`--model-limits` does not invent missing capacities or make unavailable provider
counting work. GPT OAuth preflight remains unsupported without an alternate
billing route. Cache policy requests do not guarantee cache hits. Detailed
semantics belong to Biv Core's
[authoritative contract](https://github.com/bivlabs/biv/blob/main/core/docs/core-contract.md).

```sh
# Read-only child delegation and scoped memory reading.
biv plan --provider anthropic --auth api-key --model "$MODEL" \
  --workspace "$PWD" --prompt 'Delegate two bounded read-only checks.' \
  --max-tasks 2 --task-turns 4 --memory workspace

# Selected-model context checks, without changing credentials or providers.
biv run --provider anthropic --auth api-key --model "$MODEL" \
  --workspace "$PWD" --prompt 'Inspect the requested change.' \
  --model-limits --context-margin-tokens 1024 --retries 1
```

Memory writing does not imply workspace writing or exec. Plan can read memory
and delegate read-only work but rejects `--allow-memory-write`. Descendant
execution, shared reservations and memory origin records remain runtime-owned.

### Memory on every run

On engines with `runtime.memory-controls.v1`, the conversation's memory policy
takes precedence over its read scope. `on` allows recall and automatic learning,
`recall-only` permits recall without learning, and `off` disables both.
None of these choices grants memory writes or expands the read scope.
Fresh default-on requests omit the mode. An explicit mode on an existing
`--session` is changed through compare-and-swap before the run is submitted.
An uncertain control result stops submission and reports the original request
ID and revision needed to resolve it.

`biv memory mode --workspace "$PWD" --session "$SESSION"` reads the policy;
append `on`, `recall-only` or `off` to change it without starting a run.
To resolve an uncertain change, repeat that command with the original
`--request-id` and `--expected-revision` and the same workspace, session and mode.
Existing records remain stored, and context already sent to a model cannot be
withdrawn.

`--memory off` also disables automatic learning unless an explicit
`--memory-mode` selects another policy.

Within that policy, `run` and `plan` select all memory unless `--memory` says otherwise, so every
headless and agent run gets the recall layers of the memory design: the
always-on bundle (`runtime.memory-bundle.v1`), related recall on the task
(`memory_query`, the prompt cut to 4,096 bytes) and, on workspace or all scope,
raw conversation search. `--memory off` sends no `memory_scope`, so the run
loads no memory. An agent client still loads only the user's boundaries and
agreements at user scope; the engine enforces that.

Runs never write memory directly unless `--allow-memory-write` is given.
Memory is written in two places: session-end extraction, and a relay's own
review once it ends ([memory-reflection.md](memory-reflection.md)). A relay's
goal template carries the run's `memory_scope`; with a scope the goal holds the
memory write grant for that review, and its Work steps write memory only when
the Work the relay started from had `--allow-memory-write`.

Plan agreement uses the typed `memory_gate` point: `run --from-plan` sets
`plan_agreement` on the Work it submits when that Work has a memory scope. The engine resolves it at model admission and can suppress
it after a concurrent policy change. The client does not prefetch agreement
memory into instructions or a relay checkpoint; only the typed point is kept.
For `owner_note`, the engine derives the restatement from the recorded goal
note at the next model boundary. The original note remains unchanged, and
the client sends no second instruction containing prefetched memory.

The other gate points are the relay's own: its read-only goal policy names `detour_return`, `scope_check` or
`intent_comparison` as `memory_gate` on the run it submits at that moment, and
Biv Core restates the intent and the boundaries on that run's first model
request, journaled as `memory_gate`. Only runs with the template's memory scope
take it; see [goal policy](goal-policy.md).

A relay with `user` or `all` memory needs an engine whose goal policy may read
its own goal's runs and source runs whatever their memory scope. An engine
that lets a policy read only workspace-scoped runs holds such a relay at its
first step.
Persistent process tools are already available to a build model with
`--allow-exec`; no daemon/process-administration wrappers are added here.

## Additional instructions during a run

```sh
biv steer --request-id clarify-1 --text 'Also inspect the existing test.' "$RUN"
biv steer --request-id clarify-2 --stdin "$RUN"
```

The CLI sends `POST /v1/runs/{id}/instructions` with exactly
`{"request_id":"...","text":"..."}`. Text must be nonempty and at most 64 KiB.
The receipt exposes `run_id`, `request_id`, `sequence`, and retains every unknown
JSON field. Returned IDs must match the submitted run/instruction.

The receipt means the core durably queued the instruction. It does not mean
the provider consumed it, the run completed, or permission grants changed.
Observe `instruction_applied` in the run's normal event stream for context
adoption. The in-flight model request and complete tool batch finish first.

Reuse the same explicit request ID only for an identical retransmission.
The core owns deduplication, queue limits and terminal-run rejection. Conflicts
remain errors; Biv does not silently resubmit, cancel or start another run.
Unknown JSON fields and large integer values survive typed receipt handling.

## Design integration boundary

These client request fields, receipt types and event semantics are the first
integration surface for the upcoming TUI. A screen may choose settings, submit
instructions and show admission versus application; it must not implement
compaction, task execution or memory storage itself.

Authentication and lifecycle remain Biv Core administration. Biv does not
auto-start the core, inspect credentials or fall back to a legacy profile.
