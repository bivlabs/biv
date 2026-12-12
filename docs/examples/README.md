# Recorded runtime payloads

These are selected JSONL lines from bounded synthetic live runs. Apart from the
workspace path, which reads `/Users/you/work/app`, values and native fields are
as the engine wrote them. They contain no credential records.

| File | Source run | Purpose |
| --- | --- | --- |
| `module-run.jsonl` | `3K5T3KBCHN2M767SZ5TXH2CTTW` | Header, two model attempts, real file read, delta/canonical reply, usage and terminal state |
| `team.jsonl` | `2QRVQNM2JPVKXGDMT4DN6ZL7TZ` | Group admission and two exact terminal-result adoptions |
| `failed-attempt.jsonl` | `V2OSIXEE5FEXKDZY6BD3RV7M3U` | Failed model call, stop decision and failed run |
| `model-window.jsonl` | `6FVRPQ3QXLFUZ6PBJ5GVTWWLKD` | Reported model metadata and effective preflight budget |
| `memory-grants.jsonl` | `7IUJUNKCJS6X75SWZJZEWL4BCM` | Explicit memory-write permission and pinned synthetic reference |

Sequences intentionally have gaps because these are excerpts, not complete
streams. Do not use the excerpt's final cursor to claim a complete replay or
derive arbitrary run totals. The module excerpt includes both generation usage
records; its demonstrated totals in the field map are checked against the full
source journal.

Use [field availability](../design-payloads.md) to distinguish wire data,
derived display values and absent metadata. The steering receipt shown there
comes from a deterministic client fixture, not these live records. Tool write/
command shapes are source-verified and are explicitly labelled as such.

The memory note is a canary, not a user fact or approval. Model capacities/capabilities in a sample are observations for that route at that
time, not a supported-feature catalog for the Biv screen.

## Structured plan

`plan-block.json` is the **plan subtree only**, taken from a real `biv plan`
response. The full query preserves the original run, source and native blocks;
opaque provider signatures are not copied into this example. See
[Plan plans](../plan-block.md#example).
