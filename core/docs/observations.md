# Usage and machine observations

`GET /v1/usage?workspace=ABSOLUTE_PATH` aggregates the retained journals of this
core profile. Omit workspace for all retained runs. It reads each run once and
returns its exact source cursor. Inherited conversation context is not counted
again. No provider or billing endpoint is called.

Groups are keyed by provider, auth, model and purpose: generation,
failed_attempt and compaction. Each group reports attempts, succeeded, failed,
outcome_unknown and usage_events. An attempt without terminal model metrics
has unknown outcome; it is not called successful. Compaction failures remain
in the compaction group, with failed > 0.

Each token counter (`total_input`, `ordinary_input`, `cache_read`, `cache_write`,
`output`) has `value`, `reported` and `unreported`. Value is the sum of reported
samples, or null if none were reported. A numeric value with unreported > 0 is
a **partial sum**, including when it is zero. Legacy provider-specific flat
counters are not guessed into normalized categories. Failed attempts without
reported usage contribute an unreported sample. Running snapshots may observe
metrics before the usage event arrives; rereading advances the source cursor.
Overflow returns an error instead of a wrapped or clamped total.

Scope is `retained-core-journals`. Billing and quota are `unmeasured`: this is
neither an account-wide invoice nor a subscription balance, and it excludes
activity outside this core's retained journals. Only GPT/OpenAI and
Claude/Anthropic routes are supported.

The report also carries `days` and `conversations` as `quota/usage` reads them:
the last 14 local days of the core's zone, or `days=N` of them (1 to 35), and
the latest 100 conversations with `more_conversations` counting the rest. Each
bucket's `split` divides its tokens and background by who spent them: `lead`
(the conversation's own runs), `helpers` (runs with a parent, counted by
`helper_runs`) and `other` (compaction, summaries, learning after the
conversation, checks and reflection); `total` counts every attempt once, so it
is their sum. The plan's estimated share is not divided by role: the plan is read
only at the start and end of a lead turn, which already take in its helpers, so
any division would be a guess. It stays one figure per window in `plan`.

A `biv -p --json` receipt carries the same split for its own run tree, as
`usage` with `billing: "unmeasured"`; the receipt's `plan_use` is the lead turn's share as a whole.

`GET /v1/resources?workspace=ABSOLUTE_PATH` observes the **core's** machine.
It reports collection start/end timestamps, hostname, OS/architecture, logical
CPUs, core PID, goroutines, Go heap allocation and Go runtime reserved memory.
Those Go memory values are not the machine's used RAM or process RSS.

On macOS it also reads physical memory and 1/5/15-minute load averages from
`/usr/sbin/sysctl`, page counts/page size from `/usr/bin/vm_stat`, and filesystem
capacity/available bytes from `statfs` at the requested workspace. Load is not
CPU utilization percent. Free/inactive/speculative/wired/compressor pages are
separate observations, not a guessed available-memory total. No GPU utilization
or memory pressure percentage is inferred.

Collection invokes only those fixed read-only system commands, with a bounded
context, and changes no process priority, limits or files. Missing metrics stay
null with per-source errors; other observations remain available. Non-macOS
hosts expose Go runtime measurements and an explicit unsupported-host reason.
Reports are on-demand observations, not an autonomous monitor or a second
telemetry store.

Biv's `Usage(ctx, workspace)` and `Resources(ctx, workspace)` preserve complete
original JSON. Headless commands:

```sh
biv usage
biv usage --all
biv usage --workspace /absolute/core/workspace
biv usage --all --days 7
biv resources --workspace /absolute/core/workspace
```

With a remote socket, pass a path on that core's machine. The default CLI path
is the current client directory; it is never silently translated to another
machine's home directory.
